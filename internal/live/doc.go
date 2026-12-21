// Package live lit les mains au fil de la partie, dans les fichiers que la room écrit sur le disque.
//
// Tout reste sur le PC : ce paquet ne parle pas au réseau et n'interagit pas avec le client poker.
// parse.go découpe et résume une main (Winamax, PokerStars anglais et français) ; feed.go suit les
// fichiers qui grossissent.
package live
