# Construire et publier l'agent LeakPok

**En un mot :** les versions distribuées sont construites et signées en CI, jamais sur un poste
de développement. Chaque release GitHub contient l'exe signé et son SHA-256.

---

## 1. Développer en local

```
go vet ./...
go test ./...
```

Fyne exige CGo : l'assemblage avec l'interface demande un gcc mingw-w64. Sur une machine qui en
dispose :

```
CGO_ENABLED=1 go build -ldflags "-H=windowsgui -s -w" -o leakpok-agent.exe .
```

`-H=windowsgui` supprime la console noire qui s'ouvrirait derrière la fenêtre.

Smart App Control (Windows 11) peut bloquer `gcc.exe`, non signé. Sur un tel poste, seul le Go
pur (`CGO_ENABLED=0`) reste utilisable en local ; le build complet passe par la CI.

### Serveur de développement

L'adresse du serveur (`base_url` dans `config.json`) est contrôlée au chargement. Le build normal
n'accepte que `https://leakpok.com`, plus `http(s)://localhost`, `127.0.0.1` ou `[::1]` avec un port
quelconque ; toute autre valeur retombe sur `https://leakpok.com`. Pour viser un autre hôte en
HTTPS (préproduction), construire avec le tag `leakpokdev`, jamais utilisé par la CI de release :

```
CGO_ENABLED=1 go build -tags leakpokdev -o leakpok-agent-dev.exe .
```

---

## 2. Métadonnées de l'exe

Les métadonnées vivent dans `versioninfo.json` et sont compilées en ressource Windows par
`goversioninfo` :

```
go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0
goversioninfo -o resource_windows_amd64.syso versioninfo.json
CGO_ENABLED=1 go build -ldflags "-H=windowsgui -s -w" -o leakpok-agent.exe .
```

C'est la commande exacte de la CI de release. Le `.syso` est généré, pas versionné : la CI le
refabrique à chaque run. Sans lui, l'exe n'a ni version, ni éditeur, ni manifeste, ce qui le rend
nettement plus suspect aux yeux des antivirus.

**Règle :** `CompanyName` vaut exactement `SecureMyData`, le sujet du certificat de signature.
C'est ce qui permet à l'utilisateur qui inspecte les propriétés du fichier de faire le lien avec
l'éditeur affiché par Windows.

`versioninfo.json` porte aussi `IconPath: logo.ico`, l'icône de fichier dans l'Explorateur, et
`ManifestPath: leakpok-agent.exe.manifest`, le manifeste Windows : exécution avec les droits de
l'utilisateur (`asInvoker`, jamais d'élévation) et versions de Windows prises en charge. Il ne
déclare ni mise à l'échelle ni styles visuels, que Fyne et zenity gèrent eux-mêmes.

### Antivirus : ce que le code évite

Des antivirus ont pris l'agent pour un téléchargeur. Points tenus dans le code :

- pas d'UPX ni d'autre compression de l'exe ;
- identifiant d'application fixe (`com.leakpok.agent`) ;
- notifications par l'icône de la zone de notification (`Shell_NotifyIcon`), jamais par le script
  PowerShell de Fyne (`%TEMP%\fyne-*.ps1` lancé avec `-ExecutionPolicy Bypass`) ;
- liens ouverts par `ShellExecute`, pas par `rundll32 url.dll` ;
- remplacement de l'exe en deux temps, avec reprises quand l'antivirus analyse le fichier
  (`internal/swap`) ; une instance lancée depuis la copie installée est fermée d'abord ;
- mise à jour téléchargée seulement après l'accord de l'utilisateur, puis installée si son SHA-256
  et sa signature SecureMyData sont bons.

Le message « Autorisation de téléchargement nécessaire » de Chrome et Edge tient à la réputation du
fichier, pas au code : voir la section 5.

---

## 3. Publier une version

1. Mettre le numéro dans `versioninfo.json` (quatre champs) et dans la constante `Version` de
   `internal/version/version.go`, dans le même commit.
2. Pousser un tag `v<version>` (ex. `v1.0.2`). Le workflow refuse un tag qui ne correspond pas à
   `versioninfo.json`.
3. Le workflow `.github/workflows/release.yml` enchaîne : ressources Windows, build CGo, tests,
   connexion Azure en OIDC, signature, vérification Authenticode, publication de la release.
   Il tourne dans l'environnement GitHub `release`, qui exige une approbation manuelle.

L'étape de vérification **fait échouer le job** si le statut Authenticode n'est pas `Valid` : une
release publiée vaut donc preuve de signature valide.

---

## 4. Signature

| | |
|---|---|
| Service | Azure Artifact Signing |
| Sujet | `CN=SecureMyData, O=SecureMyData, L=ROCHE, S=Isère, C=FR` |
| Horodatage | `http://timestamp.acs.microsoft.com` |

L'authentification de la CI auprès d'Azure est en **OIDC** : aucune clé privée n'existe dans ce
dépôt ni dans ses secrets. La clé de signature ne quitte jamais Azure.

Pour vérifier un exe téléchargé (PowerShell) :

```
Get-AuthenticodeSignature .\leakpok-agent.exe
Get-FileHash .\leakpok-agent.exe -Algorithm SHA256
```

Le statut doit être `Valid`, le signataire `SecureMyData`, et l'empreinte celle de la release.

---

## 5. Ce que la signature ne règle pas

Smart App Control et SmartScreen exigent une signature valide **et** une réputation établie ; un
binaire signé mais récent peut afficher un avertissement. La réputation s'accumule par empreinte
de fichier et par certificat, sur des semaines.

D'où trois règles :

- **Grouper les correctifs** : chaque nouvelle empreinte repart de zéro.
- **Ne jamais changer de certificat** : la réputation lui est attachée.
- **Soumettre chaque release au WDSI** (Windows Defender Security Intelligence).

## 6. Ce que nous ne ferons jamais

- Demander de désactiver Smart App Control (désactivation irréversible).
- Fournir un script qui retire la marque de téléchargement d'un fichier.
- Distribuer un exe auto-signé, ou faire installer un certificat racine maison.

---

## 7. Checklist de release

- [ ] `versioninfo.json` et `internal/version/version.go` portent le bon numéro, commités
- [ ] Build de release sans le tag `leakpokdev`
- [ ] Tag `v<version>` poussé, déploiement approuvé dans l'environnement `release`
- [ ] Toutes les étapes vertes, release publiée avec l'exe et son `.sha256`
- [ ] `Statut : Valid` et signataire `O=SecureMyData` dans le log
- [ ] Release soumise au WDSI
