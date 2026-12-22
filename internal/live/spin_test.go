package live

import "testing"

func TestSpin(t *testing.T) {
	for _, c := range []struct {
		name, raw string
		spin      bool
	}{
		{"Expresso", "Table: 'Expresso(1)#0' 3-max", true},
		{"Expresso Nitro", "", true},
		{"Spin & Gold #5", "", true},
		{"Twister 10€", "", true},
		{"W SERIES - TRIDENT - SPACE KO", "Table: 'TRIDENT(1)#0218' 3-max", false},
		{"ANDROMEDA", "Table: 'ANDROMEDA(1)#0007' 6-max", false},
		{"#1878551770", "Table '1878551770 1' 3-max Seat #1 is the button", true}, // PokerStars ne donne pas de nom
		{"#1878551770", "Table '1878551770 145' 8-max Seat #6 is the button", false},
	} {
		if got := (Hand{Tournament: c.name, Raw: c.raw, Players: 3}).Spin(); got != c.spin {
			t.Errorf("%q: %v", c.name, got)
		}
	}
}
