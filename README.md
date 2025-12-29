# GoTorrent

A BitTorrent client written in Go with both CLI and GUI interfaces.

## Features

- Full BitTorrent protocol support (BEP-3)
- HTTP and UDP tracker support (BEP-15)
- DHT support (BEP-5)
- Peer Exchange (PEX) support (BEP-11)
- Local Peer Discovery (LPD)
- Encryption support (disabled/preferred/required)
- IP blocklist support (P2P, DAT, CIDR formats)
- Piece-level resume - downloads continue from where they left off
- Persistent state - torrents and settings survive restarts

## Installation

### Prerequisites

- Go 1.21 or later
- For GUI: X11 development libraries (Linux)

```bash
# Ubuntu/Debian
sudo apt-get install libgl1-mesa-dev xorg-dev

# Fedora
sudo dnf install mesa-libGL-devel libXcursor-devel libXrandr-devel libXinerama-devel libXi-devel libXxf86vm-devel
```

### Building

```bash
# Clone the repository
git clone https://github.com/blubskye/go_torrent_client.git
cd go_torrent_client

# Build CLI
go build -o gotorrent ./cmd/gotorrent

# Build GUI
go build -o gotorrent-gui ./cmd/gotorrent-gui
```

## Usage

### GUI

```bash
./gotorrent-gui
```

The GUI provides:
- Add/remove torrents
- Start/stop downloads
- View transfer statistics and progress
- Manage trackers (add/remove)
- Configure settings (download directory, bandwidth limits, encryption, etc.)

### CLI

```bash
# Download a torrent
./gotorrent download path/to/file.torrent

# With options
./gotorrent download -o /path/to/download/dir -p 6881 file.torrent
```

## Configuration

Settings are stored in:
- Linux: `~/.config/gotorrent/`
- macOS: `~/Library/Application Support/gotorrent/`
- Windows: `%APPDATA%\gotorrent\`

The configuration directory contains:
- `state.json` - Application settings and torrent list
- `torrents/` - Stored .torrent files
- `resume/` - Piece-level resume data (bitfields)

## Project Structure

```
gotorrentclient/
├── cmd/
│   ├── gotorrent/      # CLI application
│   └── gotorrent-gui/  # GUI application (Fyne)
├── pkg/
│   ├── bencode/        # Bencoding encoder/decoder
│   ├── bitfield/       # Bitfield for piece tracking
│   ├── blocklist/      # IP blocklist support
│   ├── client/         # Main download orchestration
│   ├── metainfo/       # .torrent file parsing
│   ├── peer/           # Peer wire protocol
│   ├── piece/          # Piece/block management
│   └── tracker/        # HTTP & UDP tracker clients
└── README.md
```

## License

This project is licensed under the GNU Affero General Public License v3.0 - see the [LICENSE](LICENSE) file for details.

## Source

- **Repository**: [https://github.com/blubskye/go_torrent_client](https://github.com/blubskye/go_torrent_client)
- **Issues**: [https://github.com/blubskye/go_torrent_client/issues](https://github.com/blubskye/go_torrent_client/issues)

## Acknowledgments

This project was developed with reference to:
- [qBittorrent](https://github.com/qbittorrent/qBittorrent)
- [Transmission](https://github.com/transmission/transmission)
