//go:build windows

package config

import (
	"encoding/base64"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Sous Windows, le token d'upload est chiffré par DPAPI, portée utilisateur, et stocké en base64
// dans token_dpapi ; le champ token en clair reste vide sur le disque.
//
// Ce que ça protège : les autres comptes Windows du même PC, et une copie de config.json vers une
// autre machine ou une sauvegarde (le blob ne s'y déchiffre pas). Ce que ça NE protège PAS : un
// programme malveillant qui tourne sous le même utilisateur Windows peut appeler
// CryptUnprotectData comme nous. La vraie parade est côté serveur : chaque appareil relié se voit
// et se révoque depuis le site.
const secretAtRest = true

// tokenEntropy : constante publique, elle ne fait que cantonner le blob à cet usage.
var tokenEntropy = []byte("leakpok-upload-token-v1")

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func takeBlob(out *windows.DataBlob) []byte {
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
}

// protectToken chiffre le token pour l'utilisateur Windows courant.
func protectToken(token string) (string, error) {
	if token == "" {
		return "", nil
	}
	var out windows.DataBlob
	err := windows.CryptProtectData(blob([]byte(token)), nil, blob(tokenEntropy), 0, nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(takeBlob(&out)), nil
}

// unprotectToken déchiffre un blob produit par protectToken. Échec (blob corrompu, config copiée
// depuis un autre utilisateur ou un autre PC) : erreur, l'appelant traite l'app comme non reliée.
func unprotectToken(enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "", errors.New("empty token blob")
	}
	var out windows.DataBlob
	err = windows.CryptUnprotectData(blob(raw), nil, blob(tokenEntropy), 0, nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return "", err
	}
	return string(takeBlob(&out)), nil
}
