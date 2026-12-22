package player

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
)

func TestPatchBayAndRemoteCassetteArtwork(t *testing.T) {
	m := NewModel()
	baseW, baseH := lipgloss.Size(m.View(false))

	// Open patch bay matches exact cassette dimensions, shows ACTIVE for paused active device, and readout.
	m.UpdateStatus(Status{Bay: DeviceBayState{
		Open: true,
		Devices: []models.ConnectDevice{
			{ID: "self", Name: "lazyspotify", Type: "computer", IsSelf: true, IsActive: true},
			{ID: "rem", Name: "Kartikay's MacBook Air Speaker", Type: "computer", Volume: 65535},
			{ID: "off", Name: "Old Phone", Type: "smartphone", IsOffline: true},
		},
		NowPlaying: &models.ConnectNowPlaying{Paused: true},
		Cursor:     1,
	}})
	openView := m.View(false)
	if w, h := lipgloss.Size(openView); w != baseW || h != baseH {
		t.Fatalf("open bay size = %dx%d, want %dx%d", w, h, baseW, baseH)
	}
	for _, want := range []string{"OUTPUT PATCH BAY", "ACTIVE", "OFFLINE", "COMPUTER", "100%"} {
		if !strings.Contains(openView, want) {
			t.Fatalf("open bay missing %q:\n%s", want, openView)
		}
	}

	// Overflowing list scrolls with rail indicators.
	many := make([]models.ConnectDevice, 8)
	for i := range many {
		many[i] = models.ConnectDevice{ID: fmt.Sprintf("d%d", i), Name: fmt.Sprintf("Speaker %d", i), Type: "speaker"}
	}
	m.UpdateStatus(Status{Bay: DeviceBayState{Open: true, Devices: many, Cursor: 5}})
	scrolled := m.View(false)
	if !strings.Contains(scrolled, "Speaker 5") || !strings.Contains(scrolled, "▲") || !strings.Contains(scrolled, "▼") {
		t.Fatalf("scrolled bay missing cursor or rail arrows:\n%s", scrolled)
	}

	// Closed remote cassette keeps exact dimensions and renders Connect/EXT badges.
	m.UpdateStatus(Status{PlayerReady: true, Playing: true, Position: 6000, Duration: 231000, Output: "MacBook Air"})
	remoteView := m.View(false)
	if w, h := lipgloss.Size(remoteView); w != baseW || h != baseH {
		t.Fatalf("remote cassette size = %dx%d, want %dx%d", w, h, baseW, baseH)
	}
	if !strings.Contains(remoteView, "CONNECT") || !strings.Contains(remoteView, "EXT") {
		t.Fatalf("remote cassette missing Connect/EXT badges:\n%s", remoteView)
	}
}
