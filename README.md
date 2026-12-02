# LeakPok Agent

Agent Windows qui envoie automatiquement vos hand histories de poker vers
[LeakPok](https://leakpok.com). Go + Fyne, binaire autonome : aucun runtime à installer.

Le code est public pour que chacun puisse vérifier ce que l'agent lit sur sa machine et ce qu'il
envoie.

Éditeur affiché par Windows : **SecureMyData**, le titulaire du certificat de signature de LeakPok.

## Ce que l'agent lit

Uniquement des fichiers `.txt` et `.xml` (hand histories et résumés de tournoi), dans :

| Room | Dossier détecté automatiquement |
|---|---|
| Winamax | `Documents\Winamax Poker\accounts\<pseudo>\history` |
| Winamax (client 2025+) | `%APPDATA%\winamax\documents\accounts\<pseudo>\history` |
| Winamax (client AIR) | `%APPDATA%\wam.*\Local Store\documents\accounts\<pseudo>\history` |
| PokerStars | `%LOCALAPPDATA%\PokerStars[.FR/.EU]\HandHistory\<pseudo>` |
| Betclic (ancien client) | `%LOCALAPPDATA%\Betclic Poker.fr\data\<pseudo>\History` |
| Pokstats | `%APPDATA%\Pokstats\HandHistory` |

Plus les dossiers que vous ajoutez vous-même dans l'onglet **Folders**. Un dossier détecté peut
être retiré, il ne reviendra pas. La table complète est dans [`detect.go`](detect.go).

## Ce que l'agent envoie, et quand

- Quand vous collez votre token, l'agent le fait vérifier par le serveur (`GET /api/hh/whoami`),
  qui répond à quel compte il est relié (format et e-mail, affichés dans l'onglet Settings).
- Juste après, puis à chaque ajout de dossier : un envoi complet. Ensuite, toutes les 10 minutes,
  **si un fichier a changé** depuis le dernier envoi réussi. Le bouton « Send now » force un envoi.
- L'agent annonce d'abord l'empreinte SHA-1 de chaque fichier (`POST /api/hh/manifest`). Le
  serveur répond ceux qui lui manquent, et seuls ceux-là sont envoyés, en zips
  (`POST /api/hh/upload`).
- Tout passe en HTTPS vers `leakpok.com`, authentifié par votre token d'upload (`lfu_…`). Le
  token est stocké dans `%APPDATA%\LeakPok\config.json` et n'est jamais écrit dans un log.

Rien d'autre ne quitte la machine : pas de télémétrie, pas de lecture d'autres fichiers, aucune
interaction avec le client de poker.

## Vérifier l'exe téléchargé

Chaque [release](../../releases) contient l'exe signé et son SHA-256. Dans PowerShell :

```
Get-AuthenticodeSignature .\leakpok-agent.exe
Get-FileHash .\leakpok-agent.exe -Algorithm SHA256
```

Le statut doit être `Valid`, le signataire `SecureMyData`, et l'empreinte celle de la release.

## Construire

Voir [BUILD.md](BUILD.md).

## Organisation du code

| Fichier | Rôle |
|---|---|
| `main.go` | Entrée CLI et GUI, sous-commandes `send` / `detect` / `token` |
| `gui.go` | Fenêtre Fyne : onglets Upload / Folders / Settings, zone de notification |
| `engine.go` | Séquence d'envoi partagée entre CLI et GUI |
| `api.go` | Client HTTP : manifeste, upload, validation du token, retries |
| `scan.go` | Parcours des dossiers, SHA-1 (avec cache), filtrage des fichiers |
| `sniff.go` | Détection de la room par le contenu du fichier |
| `chunk.go` | Découpage en zips bornés |
| `detect.go` | Table des dossiers détectés automatiquement |
| `watcher.go` | Envoi automatique toutes les 10 minutes |
| `config.go` | Config `%APPDATA%\LeakPok\config.json`, migrations |
| `autostart_*.go` | Démarrage avec Windows (clé `Run`) |
| `singleinstance_*.go` | Une seule instance à la fois |
| `theme.go` | Palette de la marque, badges de room |

`sniff.go` reprend les signatures de format utilisées par le serveur LeakPok. Une évolution des
parsers serveur doit être répercutée ici ; `sniff_test.go` sert de garde-fou.
