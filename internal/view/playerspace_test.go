package view

import (
	"strings"
	"testing"
)

// What PLAYER_SPACE_GIB means is written with its value: how far back one goes,
// the disk that is free, and when it is not enough.
func TestPlayerSpaceLines(t *testing.T) {
	got := strings.Join(playerSpaceLines("4", 100<<30), "\n")
	for _, want := range []string{"Quanto si torna indietro senza aspettare, se guarda una persona sola: circa 68 minuti in un 1080p da 8 Mbit/s, 44 in un 1080p da 12, 13 in un 4K da 35", "Spazio libero adesso sul disco di Eminenza: 100"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "supera lo spazio libero") || !strings.Contains(strings.Join(playerSpaceLines("4,5", 3<<30), " "), "Il valore scritto supera lo spazio libero: il player si ferma prima di riempire il disco.") || playerSpaceLines("0", 1) != nil {
		t.Error("the notice of the free space")
	}
}

// The disk of the player is its buffer, for who reads; the key is as it was.
func TestTheDiskOfThePlayerIsItsBuffer(t *testing.T) {
	if got := settingInfos["PLAYER_SPACE_GIB"].Label; got != "Buffer del player" {
		t.Errorf("the name of PLAYER_SPACE_GIB: %q", got)
	}
}
