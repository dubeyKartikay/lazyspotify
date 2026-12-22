package player

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	ansi "github.com/charmbracelet/x/ansi"
	coreplayer "github.com/dubeyKartikay/lazyspotify/core/player"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
)

type DeviceBayState struct {
	Open       bool
	Devices    []models.ConnectDevice
	Target     coreplayer.PlaybackTarget
	NowPlaying *models.ConnectNowPlaying
	Cursor     int
	Loading    bool
	ErrMsg     string
}

const (
	bayInner = 36
	bayRows  = 4
)

var (
	bayBorder  = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	bayMuted   = lipgloss.NewStyle().Foreground(lipgloss.BrightBlack)
	bayWhite   = lipgloss.NewStyle().Foreground(lipgloss.White)
	bayCyan    = lipgloss.NewStyle().Foreground(lipgloss.BrightCyan)
	bayCyanB   = bayCyan.Bold(true)
	bayGreenB  = lipgloss.NewStyle().Foreground(lipgloss.BrightGreen).Bold(true)
	bayYellowB = lipgloss.NewStyle().Foreground(lipgloss.BrightYellow).Bold(true)
	bayRedB    = lipgloss.NewStyle().Foreground(lipgloss.BrightRed).Bold(true)
)

func (c *cassette) patchBayLayers(shellW, shellH int) []*lipgloss.Layer {
	innerW := shellW - 2
	accent := bayYellowB.Background(lipgloss.Black)
	title := lipgloss.NewStyle().Foreground(lipgloss.BrightMagenta).Background(lipgloss.Black).Bold(true)
	label := accent.Render(" ◎ ") + title.Render(" OUTPUT PATCH BAY ") + accent.Render(" ◎ ")
	bay := c.renderPatchBayBox()
	readout := c.renderPatchBayReadout(innerW - 4)
	legend := bayMuted.Render("⟦ ") + bayCyan.Render("j/k · ↵ PATCH · r SCAN") + bayMuted.Render(" ⟧")

	return []*lipgloss.Layer{
		lipgloss.NewLayer(label).X(1 + (innerW-lipgloss.Width(label))/2).Y(2).ID("label"),
		lipgloss.NewLayer(bay).X((shellW - lipgloss.Width(bay)) / 2).Y(3).ID("patch-bay"),
		lipgloss.NewLayer(readout).X(1 + (innerW-lipgloss.Width(readout))/2).Y(shellH - 4).ID("status-indicator"),
		lipgloss.NewLayer(legend).X(1 + (innerW-lipgloss.Width(legend))/2).Y(shellH - 3).ID("write-protect"),
	}
}

func (c *cassette) renderPatchBayBox() string {
	bay := c.deviceBay
	start, end := 0, len(bay.Devices)
	if end > bayRows {
		start = max(0, min(max(0, min(bay.Cursor, end-1))-bayRows/2, end-bayRows))
		end = start + bayRows
	}
	rail := func(l, r string, hidden int, arrow string) string {
		hint := ""
		if hidden > 0 {
			hint = fmt.Sprintf(" %s %d ", arrow, hidden)
		}
		w := ansi.StringWidth(hint)
		pad := (bayInner - w) / 2
		return bayBorder.Render(l + strings.Repeat("═", pad) + hint + strings.Repeat("═", bayInner-w-pad) + r)
	}
	bar := bayBorder.Render("║")
	center := func(s string) string {
		w := lipgloss.Width(s)
		if w >= bayInner {
			return bar + ansi.Truncate(s, bayInner, "…") + bar
		}
		l := (bayInner - w) / 2
		return bar + strings.Repeat(" ", l) + s + strings.Repeat(" ", bayInner-w-l) + bar
	}

	lines := []string{rail("╔", "╗", start, "▲")}
	switch {
	case len(bay.Devices) == 0 && bay.Loading:
		lines = append(lines, center(bayMuted.Render("Scanning Spotify Connect…")))
	case len(bay.Devices) == 0:
		lines = append(lines, center(bayMuted.Render("No Connect devices found")), center(bayMuted.Render("Open Spotify or Soloist · press r")))
	default:
		for i := start; i < end; i++ {
			lines = append(lines, bar+c.renderPatchBayRow(bay.Devices[i], i == bay.Cursor)+bar)
		}
	}
	for len(lines) < bayRows+1 {
		lines = append(lines, bar+strings.Repeat(" ", bayInner)+bar)
	}
	return strings.Join(append(lines, rail("╚", "╝", len(bay.Devices)-end, "▼")), "\n")
}

func (c *cassette) renderPatchBayRow(dev models.ConnectDevice, selected bool) string {
	nameStyle, tagStyle, dot, cursor := bayWhite, bayMuted, bayMuted.Render("○"), " "
	if dev.IsOffline {
		nameStyle, dot = bayMuted, bayMuted.Render("✕")
	} else if c.deviceBay.Target.Matches(dev) {
		dot = bayGreenB.Render("●")
	}
	if selected {
		cursor = bayCyanB.Render("▸")
		if !dev.IsOffline {
			nameStyle, tagStyle = bayCyanB, bayBorder
		}
	}
	tag := fmt.Sprintf("%d%%", volumePercent(dev.Volume, coreplayer.MaxRemoteVolume))
	switch {
	case dev.IsOffline:
		tag = "OFFLINE"
	case dev.IsActive && c.deviceBay.NowPlaying != nil && c.deviceBay.NowPlaying.Playing:
		tag, tagStyle = "♪ PLAY", bayGreenB
	case dev.IsActive:
		tag = "ACTIVE"
	case dev.IsSelf:
		tag = "LOCAL"
	}
	name := dev.Name
	if name == "" {
		name = dev.ID
	}
	tagW := ansi.StringWidth(tag)
	trimmed := ansi.Truncate(name, max(4, bayInner-7-tagW), "…")
	gap := max(1, bayInner-6-ansi.StringWidth(trimmed)-tagW)
	return " " + cursor + " " + dot + " " + nameStyle.Render(trimmed) + strings.Repeat(" ", gap) + tagStyle.Render(tag) + " "
}

func (c *cassette) renderPatchBayReadout(maxW int) string {
	bay := c.deviceBay
	switch {
	case bay.ErrMsg != "":
		return bayRedB.Render(ansi.Truncate(bay.ErrMsg, maxW, "…"))
	case bay.Loading:
		return bayYellowB.Render("● SYNCING CONNECT CLUSTER…")
	case bay.Cursor < 0 || bay.Cursor >= len(bay.Devices):
		return bayMuted.Render("SELECT AN OUTPUT CHANNEL")
	}
	dev := bay.Devices[bay.Cursor]
	kind := strings.ToUpper(dev.Type)
	if kind == "" {
		kind = "DEVICE"
	}
	switch {
	case dev.IsOffline:
		return bayMuted.Render(ansi.Truncate(kind+" · OFFLINE", maxW, "…"))
	case dev.IsSelf:
		return bayGreenB.Render(ansi.Truncate("LOCAL DECK · "+kind, maxW, "…"))
	default:
		text := fmt.Sprintf("%s · [%s] %d%%", kind, volumeBar(dev.Volume, coreplayer.MaxRemoteVolume, 8), volumePercent(dev.Volume, coreplayer.MaxRemoteVolume))
		return bayGreenB.Render(ansi.Truncate(text, maxW, "…"))
	}
}
