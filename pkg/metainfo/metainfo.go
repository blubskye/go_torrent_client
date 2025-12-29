// Package metainfo handles parsing and representing .torrent file metadata.
package metainfo

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/blubskye/gotorrentclient/pkg/bencode"
)

const (
	// HashSize is the size of a SHA1 hash in bytes.
	HashSize = 20
)

var (
	ErrInvalidTorrent   = errors.New("metainfo: invalid torrent file")
	ErrMissingInfo      = errors.New("metainfo: missing info dictionary")
	ErrMissingPieces    = errors.New("metainfo: missing pieces")
	ErrInvalidPieces    = errors.New("metainfo: pieces length not multiple of 20")
	ErrMissingName      = errors.New("metainfo: missing name")
	ErrMissingLength    = errors.New("metainfo: missing length or files")
	ErrInvalidAnnounce  = errors.New("metainfo: missing announce URL")
)

// Hash represents a 20-byte SHA1 hash.
type Hash [HashSize]byte

// String returns the hex representation of the hash.
func (h Hash) String() string {
	return fmt.Sprintf("%x", h[:])
}

// File represents a single file in a torrent.
type File struct {
	Length int64    // Size of the file in bytes
	Path   []string // Path components (e.g., ["dir", "subdir", "file.txt"])
}

// FullPath returns the full file path as a string.
func (f File) FullPath() string {
	return filepath.Join(f.Path...)
}

// Info contains the info dictionary from a torrent file.
type Info struct {
	PieceLength int64  // Size of each piece in bytes
	Pieces      []Hash // SHA1 hash of each piece
	Name        string // Suggested name for the file/directory
	Length      int64  // Total length (single file mode)
	Files       []File // List of files (multi-file mode)
	Private     bool   // Private torrent flag
}

// IsMultiFile returns true if this is a multi-file torrent.
func (i *Info) IsMultiFile() bool {
	return len(i.Files) > 0
}

// TotalLength returns the total size of all files.
func (i *Info) TotalLength() int64 {
	if !i.IsMultiFile() {
		return i.Length
	}
	var total int64
	for _, f := range i.Files {
		total += f.Length
	}
	return total
}

// NumPieces returns the number of pieces.
func (i *Info) NumPieces() int {
	return len(i.Pieces)
}

// PieceSize returns the size of a specific piece.
// The last piece may be smaller than PieceLength.
func (i *Info) PieceSize(index int) int64 {
	if index < 0 || index >= len(i.Pieces) {
		return 0
	}
	if index == len(i.Pieces)-1 {
		// Last piece
		remainder := i.TotalLength() % i.PieceLength
		if remainder == 0 {
			return i.PieceLength
		}
		return remainder
	}
	return i.PieceLength
}

// MetaInfo represents a parsed .torrent file.
type MetaInfo struct {
	InfoHash     Hash     // SHA1 hash of the bencoded info dict
	Info         Info     // The info dictionary
	Announce     string   // Primary tracker URL
	AnnounceList [][]string // Tier-based list of trackers
	CreationDate int64    // Unix timestamp of creation
	Comment      string   // Optional comment
	CreatedBy    string   // Optional creator string
	Encoding     string   // Optional encoding

	// Raw bencoded info dict (needed for info_hash calculation)
	rawInfo []byte
}

// LoadFromFile reads and parses a .torrent file.
func LoadFromFile(path string) (*MetaInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Load(f)
}

// Load parses a .torrent file from a reader.
func Load(r io.Reader) (*MetaInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse parses bencoded torrent data.
func Parse(data []byte) (*MetaInfo, error) {
	decoded, err := bencode.Unmarshal(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidTorrent, err)
	}

	dict, ok := decoded.(map[string]interface{})
	if !ok {
		return nil, ErrInvalidTorrent
	}

	mi := &MetaInfo{}

	// Parse announce
	if announce, ok := bencode.GetString(dict, "announce"); ok {
		mi.Announce = announce
	}

	// Parse announce-list (tiered trackers)
	if announceList, ok := bencode.GetList(dict, "announce-list"); ok {
		mi.AnnounceList = parseAnnounceList(announceList)
	}

	// Parse optional fields
	if creationDate, ok := bencode.GetInt(dict, "creation date"); ok {
		mi.CreationDate = creationDate
	}
	if comment, ok := bencode.GetString(dict, "comment"); ok {
		mi.Comment = comment
	}
	if createdBy, ok := bencode.GetString(dict, "created by"); ok {
		mi.CreatedBy = createdBy
	}
	if encoding, ok := bencode.GetString(dict, "encoding"); ok {
		mi.Encoding = encoding
	}

	// Parse info dictionary
	infoDict, ok := bencode.GetDict(dict, "info")
	if !ok {
		return nil, ErrMissingInfo
	}

	// Calculate info_hash from raw bencoded info dict
	// We need to re-encode the info dict to get its exact bytes
	mi.rawInfo, err = bencode.Marshal(infoDict)
	if err != nil {
		return nil, fmt.Errorf("failed to encode info dict: %w", err)
	}
	mi.InfoHash = sha1.Sum(mi.rawInfo)

	// Parse info fields
	if err := parseInfo(infoDict, &mi.Info); err != nil {
		return nil, err
	}

	return mi, nil
}

func parseInfo(dict map[string]interface{}, info *Info) error {
	// Piece length (required)
	pieceLength, ok := bencode.GetInt(dict, "piece length")
	if !ok {
		return fmt.Errorf("%w: missing piece length", ErrInvalidTorrent)
	}
	info.PieceLength = pieceLength

	// Pieces (required) - concatenated SHA1 hashes
	piecesBytes, ok := bencode.GetBytes(dict, "pieces")
	if !ok {
		return ErrMissingPieces
	}
	if len(piecesBytes)%HashSize != 0 {
		return ErrInvalidPieces
	}
	numPieces := len(piecesBytes) / HashSize
	info.Pieces = make([]Hash, numPieces)
	for i := 0; i < numPieces; i++ {
		copy(info.Pieces[i][:], piecesBytes[i*HashSize:(i+1)*HashSize])
	}

	// Name (required)
	name, ok := bencode.GetString(dict, "name")
	if !ok {
		return ErrMissingName
	}
	info.Name = name

	// Private flag (optional)
	if private, ok := bencode.GetInt(dict, "private"); ok {
		info.Private = private == 1
	}

	// Single file or multi-file mode
	if length, ok := bencode.GetInt(dict, "length"); ok {
		// Single file mode
		info.Length = length
	} else if files, ok := bencode.GetList(dict, "files"); ok {
		// Multi-file mode
		info.Files = make([]File, 0, len(files))
		for _, f := range files {
			fileDict, ok := f.(map[string]interface{})
			if !ok {
				continue
			}
			file := File{}
			if length, ok := bencode.GetInt(fileDict, "length"); ok {
				file.Length = length
			}
			if pathList, ok := bencode.GetList(fileDict, "path"); ok {
				file.Path = make([]string, 0, len(pathList))
				for _, p := range pathList {
					switch pv := p.(type) {
					case []byte:
						file.Path = append(file.Path, string(pv))
					case string:
						file.Path = append(file.Path, pv)
					}
				}
			}
			info.Files = append(info.Files, file)
		}
	} else {
		return ErrMissingLength
	}

	return nil
}

func parseAnnounceList(list []interface{}) [][]string {
	result := make([][]string, 0, len(list))
	for _, tier := range list {
		tierList, ok := tier.([]interface{})
		if !ok {
			continue
		}
		tierStrings := make([]string, 0, len(tierList))
		for _, url := range tierList {
			switch u := url.(type) {
			case []byte:
				tierStrings = append(tierStrings, string(u))
			case string:
				tierStrings = append(tierStrings, u)
			}
		}
		if len(tierStrings) > 0 {
			result = append(result, tierStrings)
		}
	}
	return result
}

// AllTrackers returns a flat list of all tracker URLs.
func (mi *MetaInfo) AllTrackers() []string {
	seen := make(map[string]bool)
	var trackers []string

	if mi.Announce != "" && !seen[mi.Announce] {
		trackers = append(trackers, mi.Announce)
		seen[mi.Announce] = true
	}

	for _, tier := range mi.AnnounceList {
		for _, url := range tier {
			if !seen[url] {
				trackers = append(trackers, url)
				seen[url] = true
			}
		}
	}

	return trackers
}

// GeneratePeerID creates a unique peer ID for this client.
// Format: -GT0001-<12 random bytes>
// GT = GoTorrent, 0001 = version 0.0.0.1
func GeneratePeerID() [20]byte {
	var peerID [20]byte
	copy(peerID[:], "-GT0001-")

	// Use crypto/rand for random bytes
	f, err := os.Open("/dev/urandom")
	if err == nil {
		defer f.Close()
		f.Read(peerID[8:])
	} else {
		// Fallback: use current time-based pseudo-random
		// This is not ideal but works as a fallback
		for i := 8; i < 20; i++ {
			peerID[i] = byte(i * 17)
		}
	}

	return peerID
}
