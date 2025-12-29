// Package blocklist provides IP filtering for BitTorrent peers.
// Supports common blocklist formats like P2P plaintext and DAT formats.
package blocklist

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// IPRange represents a range of blocked IP addresses.
type IPRange struct {
	Start net.IP
	End   net.IP
	Name  string
}

// Contains returns true if the IP is within this range.
func (r *IPRange) Contains(ip net.IP) bool {
	ip = ip.To4()
	if ip == nil {
		return false
	}
	start := r.Start.To4()
	end := r.End.To4()
	if start == nil || end == nil {
		return false
	}

	return compareIP(ip, start) >= 0 && compareIP(ip, end) <= 0
}

func compareIP(a, b net.IP) int {
	for i := 0; i < 4; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// Blocklist manages a list of blocked IP ranges.
type Blocklist struct {
	ranges   []IPRange
	mu       sync.RWMutex
	enabled  bool
	filePath string
	url      string
}

// New creates a new empty blocklist.
func New() *Blocklist {
	return &Blocklist{
		ranges:  make([]IPRange, 0),
		enabled: true,
	}
}

// SetEnabled enables or disables the blocklist.
func (b *Blocklist) SetEnabled(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.enabled = enabled
}

// IsEnabled returns whether the blocklist is enabled.
func (b *Blocklist) IsEnabled() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.enabled
}

// IsBlocked returns true if the IP address is blocked.
func (b *Blocklist) IsBlocked(ip net.IP) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if !b.enabled {
		return false
	}

	ip = ip.To4()
	if ip == nil {
		return false
	}

	// Binary search for efficiency with large blocklists
	idx := sort.Search(len(b.ranges), func(i int) bool {
		return compareIP(b.ranges[i].End.To4(), ip) >= 0
	})

	if idx < len(b.ranges) && b.ranges[idx].Contains(ip) {
		return true
	}

	return false
}

// IsBlockedAddr returns true if the address string is blocked.
func (b *Blocklist) IsBlockedAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return b.IsBlocked(ip)
}

// Count returns the number of IP ranges in the blocklist.
func (b *Blocklist) Count() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.ranges)
}

// Clear removes all entries from the blocklist.
func (b *Blocklist) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ranges = make([]IPRange, 0)
}

// Add adds an IP range to the blocklist.
func (b *Blocklist) Add(r IPRange) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ranges = append(b.ranges, r)
}

// sort sorts the ranges by start IP for binary search.
func (b *Blocklist) sort() {
	sort.Slice(b.ranges, func(i, j int) bool {
		return compareIP(b.ranges[i].Start.To4(), b.ranges[j].Start.To4()) < 0
	})
}

// LoadFromFile loads a blocklist from a file.
// Supports P2P plaintext format and eMule DAT format.
func (b *Blocklist) LoadFromFile(path string) error {
	b.filePath = path

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	var reader io.Reader = file

	// Check for gzip compression
	if strings.HasSuffix(path, ".gz") {
		gzReader, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gzReader.Close()
		reader = gzReader
	}

	return b.parse(reader)
}

// LoadFromURL downloads and loads a blocklist from a URL.
func (b *Blocklist) LoadFromURL(url string) error {
	b.url = url

	client := &http.Client{
		Timeout: 60 * time.Second,
	}

	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP error: %s", resp.Status)
	}

	var reader io.Reader = resp.Body

	// Check for gzip compression
	if strings.HasSuffix(url, ".gz") || resp.Header.Get("Content-Encoding") == "gzip" {
		gzReader, err := gzip.NewReader(resp.Body)
		if err != nil {
			return err
		}
		defer gzReader.Close()
		reader = gzReader
	}

	return b.parse(reader)
}

func (b *Blocklist) parse(reader io.Reader) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Try P2P format: Name:Start-End
		if r, ok := parseP2PLine(line); ok {
			b.ranges = append(b.ranges, r)
			continue
		}

		// Try DAT format: Start - End , Level , Name
		if r, ok := parseDATLine(line); ok {
			b.ranges = append(b.ranges, r)
			continue
		}

		// Try CIDR format: 192.168.0.0/24
		if r, ok := parseCIDRLine(line); ok {
			b.ranges = append(b.ranges, r)
			continue
		}

		// Try single IP
		if ip := net.ParseIP(line); ip != nil {
			b.ranges = append(b.ranges, IPRange{
				Start: ip,
				End:   ip,
				Name:  "Single IP",
			})
		}
	}

	if err := scanner.Err(); err != nil {
		return err
	}

	// Sort for binary search
	b.sort()

	return nil
}

// parseP2PLine parses P2P plaintext format: "Name:Start-End"
func parseP2PLine(line string) (IPRange, bool) {
	// Find the last colon (name can contain colons)
	lastColon := strings.LastIndex(line, ":")
	if lastColon == -1 {
		return IPRange{}, false
	}

	name := strings.TrimSpace(line[:lastColon])
	ipRange := strings.TrimSpace(line[lastColon+1:])

	parts := strings.Split(ipRange, "-")
	if len(parts) != 2 {
		return IPRange{}, false
	}

	start := net.ParseIP(strings.TrimSpace(parts[0]))
	end := net.ParseIP(strings.TrimSpace(parts[1]))

	if start == nil || end == nil {
		return IPRange{}, false
	}

	return IPRange{
		Start: start,
		End:   end,
		Name:  name,
	}, true
}

// parseDATLine parses eMule DAT format: "Start - End , Level , Name"
func parseDATLine(line string) (IPRange, bool) {
	parts := strings.Split(line, ",")
	if len(parts) < 2 {
		return IPRange{}, false
	}

	ipPart := strings.TrimSpace(parts[0])
	name := ""
	if len(parts) >= 3 {
		name = strings.TrimSpace(parts[2])
	}

	ipParts := strings.Split(ipPart, "-")
	if len(ipParts) != 2 {
		return IPRange{}, false
	}

	start := net.ParseIP(strings.TrimSpace(ipParts[0]))
	end := net.ParseIP(strings.TrimSpace(ipParts[1]))

	if start == nil || end == nil {
		return IPRange{}, false
	}

	return IPRange{
		Start: start,
		End:   end,
		Name:  name,
	}, true
}

// parseCIDRLine parses CIDR notation: "192.168.0.0/24"
func parseCIDRLine(line string) (IPRange, bool) {
	_, ipNet, err := net.ParseCIDR(line)
	if err != nil {
		return IPRange{}, false
	}

	// Calculate the last IP in the range
	start := ipNet.IP.To4()
	if start == nil {
		return IPRange{}, false
	}

	mask := ipNet.Mask
	end := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		end[i] = start[i] | ^mask[i]
	}

	return IPRange{
		Start: start,
		End:   end,
		Name:  "CIDR Block",
	}, true
}

// SaveToFile saves the blocklist to a file in P2P format.
func (b *Blocklist) SaveToFile(path string) error {
	b.mu.RLock()
	defer b.mu.RUnlock()

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := bufio.NewWriter(file)
	defer writer.Flush()

	for _, r := range b.ranges {
		fmt.Fprintf(writer, "%s:%s-%s\n", r.Name, r.Start, r.End)
	}

	return nil
}

// Stats returns statistics about the blocklist.
type Stats struct {
	Enabled    bool
	RangeCount int
	FilePath   string
	URL        string
}

// Stats returns blocklist statistics.
func (b *Blocklist) Stats() Stats {
	b.mu.RLock()
	defer b.mu.RUnlock()

	return Stats{
		Enabled:    b.enabled,
		RangeCount: len(b.ranges),
		FilePath:   b.filePath,
		URL:        b.url,
	}
}
