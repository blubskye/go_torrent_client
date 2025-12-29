// GoTorrent - A BitTorrent client written in Go
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/blubskye/gotorrentclient/pkg/client"
	"github.com/blubskye/gotorrentclient/pkg/metainfo"
)

const version = "0.1.0"

func main() {
	// Parse flags
	torrentPath := flag.String("torrent", "", "Path to .torrent file")
	outputDir := flag.String("output", ".", "Download directory")
	port := flag.Uint("port", 6881, "Port to listen on")
	maxConns := flag.Int("max-connections", 50, "Maximum peer connections")
	showVersion := flag.Bool("version", false, "Show version")
	verbose := flag.Bool("verbose", false, "Verbose output")
	tuiMode := flag.Bool("tui", false, "Use TUI mode (default: simple progress)")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "GoTorrent v%s - A BitTorrent client written in Go\n\n", version)
		fmt.Fprintf(os.Stderr, "Usage: %s [options] -torrent <file.torrent>\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "Options:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nExamples:\n")
		fmt.Fprintf(os.Stderr, "  %s -torrent ubuntu.torrent\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s -torrent ubuntu.torrent -output ~/Downloads\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s -torrent ubuntu.torrent -tui\n", os.Args[0])
	}

	flag.Parse()

	if *showVersion {
		fmt.Printf("GoTorrent v%s\n", version)
		os.Exit(0)
	}

	if *torrentPath == "" {
		fmt.Fprintln(os.Stderr, "Error: -torrent flag is required")
		flag.Usage()
		os.Exit(1)
	}

	// Load torrent file
	mi, err := metainfo.LoadFromFile(*torrentPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading torrent: %v\n", err)
		os.Exit(1)
	}

	// Print torrent info
	fmt.Printf("Torrent: %s\n", mi.Info.Name)
	fmt.Printf("Size: %s\n", formatBytes(mi.Info.TotalLength()))
	fmt.Printf("Pieces: %d x %s\n", mi.Info.NumPieces(), formatBytes(mi.Info.PieceLength))
	fmt.Printf("Info Hash: %s\n", mi.InfoHash)
	fmt.Printf("Trackers: %d\n", len(mi.AllTrackers()))
	if mi.Info.IsMultiFile() {
		fmt.Printf("Files: %d\n", len(mi.Info.Files))
	}
	fmt.Println()

	// Create download directory
	downloadDir, err := filepath.Abs(*outputDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid output directory: %v\n", err)
		os.Exit(1)
	}

	// Create client
	cfg := client.DefaultConfig()
	cfg.DownloadDir = downloadDir
	cfg.Port = uint16(*port)
	cfg.MaxConnections = *maxConns

	c := client.New(mi, cfg)

	if *verbose {
		c.Logger = log.New(os.Stdout, "[gotorrent] ", log.LstdFlags)
	}

	// Handle signals
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigCh
		fmt.Println("\nShutting down...")
		c.Stop()
	}()

	// Start download
	if *tuiMode {
		runTUI(c)
	} else {
		runSimple(c)
	}
}

func runSimple(c *client.Client) {
	// Set up callbacks
	done := make(chan struct{})

	c.OnComplete = func() {
		close(done)
	}

	c.OnError = func(err error) {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	}

	c.OnProgress = func(stats client.Stats) {
		printProgress(stats)
	}

	// Start
	if err := c.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start: %v\n", err)
		os.Exit(1)
	}

	// Wait for completion
	select {
	case <-done:
		fmt.Println("\nDownload complete!")
	}

	c.Stop()
}

func printProgress(stats client.Stats) {
	bar := progressBar(stats.Progress, 30)
	fmt.Printf("\r%s %.1f%% | %s/s | Peers: %d/%d | %s of %s        ",
		bar,
		stats.Progress,
		formatBytes(int64(stats.DownloadSpeed)),
		stats.PeersConnected,
		stats.PeersTotal,
		formatBytes(stats.Downloaded),
		formatBytes(int64(stats.PiecesTotal)*16384), // Approximate
	)
}

func progressBar(percent float64, width int) string {
	filled := int(percent / 100 * float64(width))
	if filled > width {
		filled = width
	}
	bar := make([]byte, width)
	for i := 0; i < width; i++ {
		if i < filled {
			bar[i] = '='
		} else if i == filled {
			bar[i] = '>'
		} else {
			bar[i] = ' '
		}
	}
	return "[" + string(bar) + "]"
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
