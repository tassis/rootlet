package minecraft

import (
	"reflect"
	"testing"
)

func TestPlayerListUnderstandsEmptyAndFormattedResponses(t *testing.T) {
	provider := New("", nil)
	for _, tc := range []struct {
		response       string
		players        []string
		count, maximum int
	}{
		{"There are 2 of a max of 20 players online: Alex, Steve", []string{"Alex", "Steve"}, 2, 20},
		{"There are 0 of a max of 12 players online:", []string{}, 0, 12},
		{"§aThere are 1 of a max of 8 players online: §bBuilder", []string{"Builder"}, 1, 8},
	} {
		players, count, maximum, err := provider.ParsePlayers(tc.response)
		if err != nil || !reflect.DeepEqual(players, tc.players) || count != tc.count || maximum != tc.maximum {
			t.Fatalf("players = %#v, %d/%d, %v", players, count, maximum, err)
		}
	}
	if _, _, _, err := provider.ParsePlayers("plugin replaced this command"); err == nil {
		t.Fatal("unknown response accepted")
	}
}
