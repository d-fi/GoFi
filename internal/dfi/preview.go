package dfi

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"github.com/d-fi/GoFi/api"
	"github.com/d-fi/GoFi/types"
)

// ErrNoPreview is returned when Deezer has no preview clip for a track.
var ErrNoPreview = errors.New("no preview available for this track")

// ErrNoPreviewPlayer is returned when no command line audio player was found.
var ErrNoPreviewPlayer = errors.New(`no audio player found for pre-listening. Install mpv or ffmpeg (ffplay), or set "previewPlayer" in the config`)

// ResolvePreviewURL returns the URL of Deezer's 30 second preview clip for a track.
// The MEDIA entries already delivered with the track are used first. Otherwise the
// public API is asked, which always returns a freshly signed link, and finally the
// gateway API.
func ResolvePreviewURL(sngID string, media []types.MediaType) (string, error) {
	if url := previewFromMedia(media); url != "" {
		return url, nil
	}
	if sngID == "" {
		return "", ErrNoPreview
	}
	publicTrack, publicErr := api.GetTrackInfoPublicApi(sngID)
	if publicErr == nil && strings.HasPrefix(publicTrack.Preview, "https://") {
		return publicTrack.Preview, nil
	}
	track, gatewayErr := api.GetTrackInfo(sngID)
	if gatewayErr == nil {
		if url := previewFromMedia(track.MEDIA); url != "" {
			return url, nil
		}
	}
	// Only when Deezer could not be asked at all, report why instead of "no preview".
	if publicErr != nil && gatewayErr != nil {
		return "", fmt.Errorf("unable to look up the preview: %w", publicErr)
	}
	return "", ErrNoPreview
}

func previewFromMedia(media []types.MediaType) string {
	for _, item := range media {
		if item.TYPE == "preview" && strings.HasPrefix(item.HREF, "https://") {
			return item.HREF
		}
	}
	return ""
}

type playerCommand struct {
	name string
	args func(url string) []string
}

// Ordered by preference; the first one found in PATH is used.
var knownPreviewPlayers = []playerCommand{
	{"mpv", func(url string) []string { return []string{"--no-video", "--really-quiet", "--no-terminal", url} }},
	{"ffplay", func(url string) []string { return []string{"-nodisp", "-autoexit", "-loglevel", "quiet", url} }},
	{"cvlc", func(url string) []string { return []string{"--play-and-exit", "--quiet", url} }},
	{"vlc", func(url string) []string { return []string{"--intf", "dummy", "--play-and-exit", "--quiet", url} }},
	{"mpg123", func(url string) []string { return []string{"-q", url} }},
}

// Windows fallback without extra software: WPF MediaPlayer through PowerShell.
var powershellPreviewPlayer = playerCommand{"powershell", func(url string) []string {
	script := "Add-Type -AssemblyName PresentationCore; " +
		"$p = New-Object System.Windows.Media.MediaPlayer; " +
		"$p.Open([uri]'" + strings.ReplaceAll(url, "'", "''") + "'); $p.Play(); " +
		"$i = 0; while (-not $p.NaturalDuration.HasTimeSpan -and $i -lt 50) { Start-Sleep -Milliseconds 100; $i++ }; " +
		"$d = if ($p.NaturalDuration.HasTimeSpan) { $p.NaturalDuration.TimeSpan.TotalSeconds } else { 30 }; " +
		"Start-Sleep -Seconds ([math]::Ceiling([math]::Min($d, 40)))"
	return []string{"-NoProfile", "-NonInteractive", "-Command", script}
}}

var lookPath = exec.LookPath

func resolvePreviewPlayer(custom string) (playerCommand, bool) {
	if fields := strings.Fields(custom); len(fields) > 0 {
		name, rest := fields[0], fields[1:]
		return playerCommand{name, func(url string) []string {
			args := make([]string, 0, len(rest)+1)
			replaced := false
			for _, arg := range rest {
				if arg == "{url}" {
					arg = url
					replaced = true
				}
				args = append(args, arg)
			}
			if !replaced {
				args = append(args, url)
			}
			return args
		}}, true
	}
	for _, player := range knownPreviewPlayers {
		if _, err := lookPath(player.name); err == nil {
			return player, true
		}
	}
	if runtime.GOOS == "windows" {
		return powershellPreviewPlayer, true
	}
	return playerCommand{}, false
}

// PreviewPlayer plays preview clips through an external command line player,
// one clip at a time.
type PreviewPlayer struct {
	mu      sync.Mutex
	player  playerCommand
	found   bool
	current *exec.Cmd
}

// NewPreviewPlayer creates a player. custom is the optional "previewPlayer"
// config value, e.g. "mpv --no-video"; the URL is appended or replaces "{url}".
func NewPreviewPlayer(custom string) *PreviewPlayer {
	player, found := resolvePreviewPlayer(custom)
	return &PreviewPlayer{player: player, found: found}
}

// Play stops the current clip and starts playing url.
func (p *PreviewPlayer) Play(url string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopLocked()
	if !p.found {
		return ErrNoPreviewPlayer
	}
	// The command is either from the fixed player list or the user's own config.
	cmd := exec.Command(p.player.name, p.player.args(url)...) //nolint:gosec // G204: intended, see above
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("unable to start %s: %w", p.player.name, err)
	}
	p.current = cmd
	go func() {
		_ = cmd.Wait()
		p.mu.Lock()
		if p.current == cmd {
			p.current = nil
		}
		p.mu.Unlock()
	}()
	return nil
}

// Playing reports whether a clip is currently playing.
func (p *PreviewPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.current != nil
}

// Stop stops the current clip, if any.
func (p *PreviewPlayer) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopLocked()
}

func (p *PreviewPlayer) stopLocked() {
	if p.current != nil && p.current.Process != nil {
		_ = p.current.Process.Kill()
	}
	p.current = nil
}
