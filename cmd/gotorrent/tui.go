package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/blubskye/gotorrentclient/pkg/client"
)

// TUI provides a terminal user interface for the BitTorrent client.
type TUI struct {
	client    *client.Client
	lastStats client.Stats
	startTime time.Time
	running   bool
}

func runTUI(c *client.Client) {
	tui := &TUI{
		client:    c,
		startTime: time.Now(),
		running:   true,
	}

	done := make(chan struct{})

	c.OnComplete = func() {
		tui.running = false
		close(done)
	}

	c.OnError = func(err error) {
		tui.running = false
		fmt.Fprintf(os.Stderr, "\nError: %v\n", err)
	}

	// Start download
	if err := c.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start: %v\n", err)
		os.Exit(1)
	}

	// Render loop
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	// Clear screen and hide cursor
	fmt.Print("\033[2J\033[H\033[?25l")
	defer fmt.Print("\033[?25h") // Show cursor on exit

	for tui.running {
		select {
		case <-done:
			tui.render()
			fmt.Println("\n\n  Download complete! Press Ctrl+C to exit.")
			c.Wait()
			return
		case <-ticker.C:
			tui.render()
		}
	}
}

func (t *TUI) render() {
	stats := t.client.Stats()
	t.lastStats = stats

	elapsed := time.Since(t.startTime)
	eta := calculateETA(stats)

	// Move cursor to top
	fmt.Print("\033[H")

	// Header
	fmt.Println(colorize("╔══════════════════════════════════════════════════════════════════════════════╗", cyan))
	fmt.Printf(colorize("║", cyan)+"  %s  "+colorize("║", cyan)+"\n", centerText("GoTorrent v"+version, 74))
	fmt.Println(colorize("╠══════════════════════════════════════════════════════════════════════════════╣", cyan))

	// Torrent info
	name := t.client.Name()
	if len(name) > 60 {
		name = name[:57] + "..."
	}
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n", "Name: "+name)
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n", fmt.Sprintf("Size: %s | State: %s", formatBytes(t.client.TotalSize()), t.client.State()))
	fmt.Println(colorize("╠══════════════════════════════════════════════════════════════════════════════╣", cyan))

	// Progress bar
	progressWidth := 60
	progress := renderProgressBar(stats.Progress, progressWidth)
	fmt.Printf(colorize("║", cyan)+" Progress: %s %5.1f%% "+colorize("║", cyan)+"\n", progress, stats.Progress)
	fmt.Println(colorize("╠══════════════════════════════════════════════════════════════════════════════╣", cyan))

	// Stats
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n",
		fmt.Sprintf("Downloaded: %s | Uploaded: %s", formatBytes(stats.Downloaded), formatBytes(stats.Uploaded)))
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n",
		fmt.Sprintf("Speed: ↓ %s/s | ↑ %s/s", formatBytes(int64(stats.DownloadSpeed)), formatBytes(int64(stats.UploadSpeed))))
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n",
		fmt.Sprintf("Peers: %d connected / %d total", stats.PeersConnected, stats.PeersTotal))
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n",
		fmt.Sprintf("Pieces: %d / %d complete", stats.PiecesComplete, stats.PiecesTotal))
	fmt.Println(colorize("╠══════════════════════════════════════════════════════════════════════════════╣", cyan))

	// Time info
	fmt.Printf(colorize("║", cyan)+" %-76s "+colorize("║", cyan)+"\n",
		fmt.Sprintf("Elapsed: %s | ETA: %s", formatDuration(elapsed), eta))
	fmt.Println(colorize("╚══════════════════════════════════════════════════════════════════════════════╝", cyan))

	// Footer
	fmt.Println()
	fmt.Println(colorize("  Press Ctrl+C to stop", dim))
}

func renderProgressBar(percent float64, width int) string {
	filled := int(percent / 100 * float64(width))
	if filled > width {
		filled = width
	}
	if filled < 0 {
		filled = 0
	}

	bar := strings.Builder{}
	bar.WriteString(colorize("[", white))

	for i := 0; i < width; i++ {
		if i < filled {
			bar.WriteString(colorize("█", green))
		} else if i == filled {
			bar.WriteString(colorize("▓", yellow))
		} else {
			bar.WriteString(colorize("░", dim))
		}
	}

	bar.WriteString(colorize("]", white))
	return bar.String()
}

func calculateETA(stats client.Stats) string {
	if stats.DownloadSpeed <= 0 {
		return "∞"
	}

	remaining := int64(stats.PiecesTotal-stats.PiecesComplete) * 16384 // Approximate bytes remaining
	if remaining <= 0 {
		return "Complete"
	}

	seconds := float64(remaining) / stats.DownloadSpeed
	return formatDuration(time.Duration(seconds) * time.Second)
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second

	if h > 0 {
		return fmt.Sprintf("%dh %dm %ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func centerText(s string, width int) string {
	if len(s) >= width {
		return s[:width]
	}
	padding := (width - len(s)) / 2
	return strings.Repeat(" ", padding) + s + strings.Repeat(" ", width-len(s)-padding)
}

// ANSI color codes
const (
	reset  = "\033[0m"
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	blue   = "\033[34m"
	cyan   = "\033[36m"
	white  = "\033[37m"
	dim    = "\033[2m"
	bold   = "\033[1m"
)

func colorize(s, color string) string {
	return color + s + reset
}
