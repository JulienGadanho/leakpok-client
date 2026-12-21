// Package starred garde les mains marquées d'une étoile et les synchronise avec LeakPok Run.
//
// store.go : la liste, dans %APPDATA%\LeakPok\starred.json. Une étoile mise hors ligne n'est pas
// perdue. sync.go : l'envoi, les retraits et le retour des changements faits sur le site.
//
// Seules ces mains partent, une par une, avec leur texte exact. Aucun calcul n'est lancé d'ici : c'est
// le joueur qui le demande, sur le site.
package starred
