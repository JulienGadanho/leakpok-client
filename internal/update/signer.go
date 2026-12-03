package update

import (
	"bytes"
	"crypto/x509"
	"crypto/x509/pkix"
	"debug/pe"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"slices"
	"strings"
)

// Éditeur attendu des exe de mise à jour. Azure Artifact Signing émet des certificats valables
// quelques jours seulement : épingler une empreinte de certificat casserait les mises à jour dès
// le certificat suivant. On épingle donc l'identité vérifiée par Microsoft (le sujet) et l'autorité
// qui l'a émise. La validité de la chaîne, elle, est contrôlée par Windows (WinVerifyTrust).
const (
	publisherName    = "SecureMyData"
	publisherCountry = "FR"
	// Autorités intermédiaires d'Artifact Signing (« … EOC CA 04 », « … AOC CA 02 », etc.).
	publisherIssuerPrefix = "Microsoft ID Verified CS "
	publisherIssuerOrg    = "Microsoft Corporation"
)

// checkPublisher : le certificat signataire est-il bien celui de SecureMyData, émis par Microsoft ?
func checkPublisher(c *x509.Certificate) error {
	s := c.Subject
	if s.CommonName != publisherName || !slices.Equal(s.Organization, []string{publisherName}) ||
		!slices.Equal(s.Country, []string{publisherCountry}) {
		return fmt.Errorf("unexpected publisher %q", s.String())
	}
	if !strings.HasPrefix(c.Issuer.CommonName, publisherIssuerPrefix) ||
		!slices.Contains(c.Issuer.Organization, publisherIssuerOrg) {
		return fmt.Errorf("unexpected certificate issuer %q", c.Issuer.String())
	}
	if !slices.Contains(c.ExtKeyUsage, x509.ExtKeyUsageCodeSigning) {
		return errors.New("certificate is not a code signing certificate")
	}
	return nil
}

// peSignerCertificate : certificat du signataire principal de l'exe, lu dans sa table de sécurité
// (signature Authenticode intégrée). C'est la signature que WinVerifyTrust contrôle : la première
// entrée de la table, avec un seul SignerInfo.
func peSignerCertificate(path string) (*x509.Certificate, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	p, err := pe.NewFile(f)
	if err != nil {
		return nil, fmt.Errorf("not a PE file: %w", err)
	}
	defer p.Close()

	var dirs []pe.DataDirectory
	switch oh := p.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		dirs = oh.DataDirectory[:min(oh.NumberOfRvaAndSizes, 16)]
	case *pe.OptionalHeader32:
		dirs = oh.DataDirectory[:min(oh.NumberOfRvaAndSizes, 16)]
	default:
		return nil, errors.New("PE file without optional header")
	}
	const securityDir = 4 // IMAGE_DIRECTORY_ENTRY_SECURITY : offset FICHIER, pas une RVA
	if len(dirs) <= securityDir || dirs[securityDir].Size < 8 {
		return nil, errors.New("file is not signed")
	}
	d := dirs[securityDir]
	if d.Size > 1<<20 {
		return nil, errors.New("signature table too large")
	}
	table := make([]byte, d.Size)
	if _, err := f.ReadAt(table, int64(d.VirtualAddress)); err != nil && err != io.EOF {
		return nil, err
	}
	// WIN_CERTIFICATE : dwLength, wRevision, wCertificateType, puis la signature PKCS#7.
	length := binary.LittleEndian.Uint32(table[0:4])
	certType := binary.LittleEndian.Uint16(table[6:8])
	if certType != 0x0002 || length < 8 || length > d.Size {
		return nil, errors.New("unsupported signature format")
	}
	return pkcs7Signer(table[8:length])
}

var oidSignedData = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}

type pkcs7ContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"explicit,tag:0"`
}

type pkcs7SignedData struct {
	Version          int
	DigestAlgorithms asn1.RawValue
	ContentInfo      asn1.RawValue
	Certificates     asn1.RawValue     `asn1:"optional,tag:0"`
	CRLs             asn1.RawValue     `asn1:"optional,tag:1"`
	SignerInfos      []pkcs7SignerInfo `asn1:"set"`
}

type pkcs7SignerInfo struct {
	Version            int
	SID                asn1.RawValue
	DigestAlgorithm    pkix.AlgorithmIdentifier
	AuthAttributes     asn1.RawValue `asn1:"optional,tag:0"`
	SignatureAlgorithm pkix.AlgorithmIdentifier
	Signature          []byte
	UnauthAttributes   asn1.RawValue `asn1:"optional,tag:1"`
}

type pkcs7IssuerAndSerial struct {
	Issuer asn1.RawValue
	Serial *big.Int
}

// pkcs7Signer : retrouve, parmi les certificats embarqués, celui du SignerInfo unique.
func pkcs7Signer(der []byte) (*x509.Certificate, error) {
	var ci pkcs7ContentInfo
	if _, err := asn1.Unmarshal(der, &ci); err != nil {
		return nil, fmt.Errorf("unreadable signature: %w", err)
	}
	if !ci.ContentType.Equal(oidSignedData) {
		return nil, errors.New("signature is not PKCS#7 SignedData")
	}
	var sd pkcs7SignedData
	// Content est l'élément [0] EXPLICIT lui-même : la SignedData est son contenu (Bytes).
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		return nil, fmt.Errorf("unreadable SignedData: %w", err)
	}
	if len(sd.SignerInfos) != 1 {
		return nil, fmt.Errorf("expected one signer, found %d", len(sd.SignerInfos))
	}
	certs, err := x509.ParseCertificates(sd.Certificates.Bytes)
	if err != nil {
		return nil, fmt.Errorf("unreadable certificates: %w", err)
	}
	sid := sd.SignerInfos[0].SID
	for _, c := range certs {
		switch {
		case sid.Class == asn1.ClassUniversal && sid.Tag == asn1.TagSequence:
			var ias pkcs7IssuerAndSerial
			if _, err := asn1.Unmarshal(sid.FullBytes, &ias); err != nil {
				return nil, fmt.Errorf("unreadable signer identifier: %w", err)
			}
			if bytes.Equal(c.RawIssuer, ias.Issuer.FullBytes) && c.SerialNumber.Cmp(ias.Serial) == 0 {
				return c, nil
			}
		case sid.Class == asn1.ClassContextSpecific && sid.Tag == 0:
			if len(c.SubjectKeyId) > 0 && bytes.Equal(c.SubjectKeyId, sid.Bytes) {
				return c, nil
			}
		}
	}
	return nil, errors.New("signer certificate not found in signature")
}
