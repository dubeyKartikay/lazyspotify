package displayscreen

import (
	"testing"

	ansi "github.com/charmbracelet/x/ansi"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/common"
)

func TestScrollTextDoesNotGoBlankAcrossTicks(t *testing.T) {
	m := NewModel()
	m.SetDisplayFromSong(common.SongInfo{
		Title:  "A Very Long Track Title",
		Artist: "A Verbose Artist",
		Album:  "An Even Longer Album Name",
	})

	const width = 12
	frames := len(m.display) * 2
	if frames == 0 {
		t.Fatal("expected non-empty display")
	}

	for i := 0; i < frames; i++ {
		frame := m.scrollText(m.display, width)
		if ansi.StringWidth(frame) == 0 {
			t.Fatalf("blank frame at tick %d with offset %d", i, m.scrollOffset)
		}
		m.NextFrame()
	}
}

func TestSetDisplayFromSongOmitsEmptySegments(t *testing.T) {
	m := NewModel()
	m.SetDisplayFromSong(common.SongInfo{
		Title: "Misty",
		Album: "A Shade Of Blue",
	})
	plain := ansi.Strip(m.display)
	if plain != "Misty • A Shade Of Blue" {
		t.Fatalf("plain display = %q, want %q", plain, "Misty • A Shade Of Blue")
	}
}
