// GoTorrent GUI - A graphical BitTorrent client written in Go
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/blubskye/gotorrentclient/pkg/client"
	"github.com/blubskye/gotorrentclient/pkg/metainfo"
)

const version = "0.1.0"

// TorrentEntry represents a torrent in the list.
type TorrentEntry struct {
	Client      *client.Client
	MetaInfo    *metainfo.MetaInfo
	Progress    float64
	Status      string
	TorrentFile string // Path to the stored .torrent file
	AddedTime   int64  // Unix timestamp when added
}

// Settings holds application settings.
type Settings struct {
	DownloadDir     string
	Port            int
	MaxConnections  int
	MaxDownloadRate int64
	MaxUploadRate   int64
	EnableDHT       bool
	EnablePEX       bool
	EnableLPD       bool
	Encryption      int // 0=disabled, 1=preferred, 2=required
	BlocklistPath   string
	BlocklistURL    string
}

// DefaultSettings returns default application settings.
func DefaultSettings() Settings {
	return Settings{
		DownloadDir:    getDefaultDownloadDir(),
		Port:           6881,
		MaxConnections: 50,
		EnableDHT:      true,
		EnablePEX:      true,
		EnableLPD:      true,
		Encryption:     1, // Preferred
	}
}

// SavedTorrent represents a torrent's persistent state.
type SavedTorrent struct {
	TorrentFile string  `json:"torrent_file"` // Path to copied .torrent file
	InfoHash    string  `json:"info_hash"`    // Hex-encoded info hash
	Progress    float64 `json:"progress"`     // Download progress 0-100
	AddedTime   int64   `json:"added_time"`   // Unix timestamp when added
}

// AppState represents the persistent application state.
type AppState struct {
	Settings Settings       `json:"settings"`
	Torrents []SavedTorrent `json:"torrents"`
}

// getDataDir returns the application data directory.
func getDataDir() string {
	configDir, err := os.UserConfigDir()
	if err != nil {
		configDir = "."
	}
	dataDir := filepath.Join(configDir, "gotorrent")
	os.MkdirAll(dataDir, 0755)
	return dataDir
}

// getTorrentsDir returns the directory where .torrent files are stored.
func getTorrentsDir() string {
	torrentsDir := filepath.Join(getDataDir(), "torrents")
	os.MkdirAll(torrentsDir, 0755)
	return torrentsDir
}

// getStateFilePath returns the path to the state file.
func getStateFilePath() string {
	return filepath.Join(getDataDir(), "state.json")
}

// getResumeDataDir returns the directory for resume data files.
func getResumeDataDir() string {
	resumeDir := filepath.Join(getDataDir(), "resume")
	os.MkdirAll(resumeDir, 0755)
	return resumeDir
}

// getResumeDataPath returns the path for a torrent's resume data.
func getResumeDataPath(infoHash [20]byte) string {
	return filepath.Join(getResumeDataDir(), fmt.Sprintf("%x.bitfield", infoHash))
}

// copyTorrentFile copies a .torrent file to the data directory.
func copyTorrentFile(srcPath string) (string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	// Use the original filename
	filename := filepath.Base(srcPath)
	dstPath := filepath.Join(getTorrentsDir(), filename)

	// If file already exists with same name, add timestamp
	if _, err := os.Stat(dstPath); err == nil {
		ext := filepath.Ext(filename)
		base := filename[:len(filename)-len(ext)]
		dstPath = filepath.Join(getTorrentsDir(), fmt.Sprintf("%s_%d%s", base, time.Now().Unix(), ext))
	}

	dst, err := os.Create(dstPath)
	if err != nil {
		return "", err
	}
	defer dst.Close()

	_, err = io.Copy(dst, src)
	if err != nil {
		return "", err
	}

	return dstPath, nil
}

// App holds the application state.
type App struct {
	fyneApp    fyne.App
	mainWindow fyne.Window
	torrents   []*TorrentEntry
	mu         sync.RWMutex

	// Track selected items
	selectedID        int
	selectedTrackerID int

	// UI components
	torrentList   *widget.List
	progressBar   *widget.ProgressBar
	statusLabel   *widget.Label
	downloadLabel *widget.Label
	uploadLabel   *widget.Label
	peersLabel    *widget.Label
	speedLabel    *widget.Label
	dhtLabel      *widget.Label
	trackerList   *widget.List

	settings Settings
}

// saveState saves the application state to disk.
func (a *App) saveState() error {
	a.mu.RLock()
	defer a.mu.RUnlock()

	state := AppState{
		Settings: a.settings,
		Torrents: make([]SavedTorrent, 0, len(a.torrents)),
	}

	for _, entry := range a.torrents {
		saved := SavedTorrent{
			TorrentFile: entry.TorrentFile,
			InfoHash:    fmt.Sprintf("%x", entry.MetaInfo.InfoHash),
			Progress:    entry.Progress,
			AddedTime:   entry.AddedTime,
		}
		state.Torrents = append(state.Torrents, saved)
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(getStateFilePath(), data, 0644)
}

// loadState loads the application state from disk.
func (a *App) loadState() error {
	data, err := os.ReadFile(getStateFilePath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil // No state file yet, that's fine
		}
		return err
	}

	var state AppState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}

	// Restore settings
	a.settings = state.Settings

	// Restore torrents
	for _, saved := range state.Torrents {
		// Check if torrent file still exists
		if _, err := os.Stat(saved.TorrentFile); os.IsNotExist(err) {
			continue // Skip if torrent file is gone
		}

		mi, err := metainfo.LoadFromFile(saved.TorrentFile)
		if err != nil {
			continue // Skip if can't load
		}

		cfg := client.DefaultConfig()
		cfg.DownloadDir = a.settings.DownloadDir
		cfg.Port = uint16(a.settings.Port)
		cfg.MaxConnections = a.settings.MaxConnections
		cfg.MaxDownloadRate = a.settings.MaxDownloadRate
		cfg.MaxUploadRate = a.settings.MaxUploadRate
		cfg.EnableDHT = a.settings.EnableDHT
		cfg.EnablePEX = a.settings.EnablePEX
		cfg.EnableLPD = a.settings.EnableLPD
		cfg.Encryption = client.EncryptionMode(a.settings.Encryption)
		cfg.BlocklistPath = a.settings.BlocklistPath
		cfg.BlocklistURL = a.settings.BlocklistURL
		cfg.ResumeDataPath = getResumeDataPath(mi.InfoHash)

		c := client.New(mi, cfg)

		// Load resume data to restore piece-level progress
		if err := c.LoadResumeData(); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to load resume data for %s: %v\n", mi.Info.Name, err)
		}

		// Get actual progress from loaded bitfield
		stats := c.Stats()

		entry := &TorrentEntry{
			Client:      c,
			MetaInfo:    mi,
			Progress:    stats.Progress,
			Status:      "Stopped",
			TorrentFile: saved.TorrentFile,
			AddedTime:   saved.AddedTime,
		}

		a.torrents = append(a.torrents, entry)
	}

	return nil
}

func main() {
	a := app.NewWithID("com.gotorrent.gui")
	a.Settings().SetTheme(theme.DarkTheme())

	mainApp := &App{
		fyneApp:           a,
		torrents:          make([]*TorrentEntry, 0),
		settings:          DefaultSettings(),
		selectedID:        -1,
		selectedTrackerID: -1,
	}

	// Load saved state
	if err := mainApp.loadState(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to load state: %v\n", err)
	}

	mainApp.createUI()

	// Set up close handler to save state
	mainApp.mainWindow.SetCloseIntercept(func() {
		// Stop all active torrents
		mainApp.mu.RLock()
		for _, entry := range mainApp.torrents {
			if entry.Client.State() != client.StateStopped {
				entry.Client.Stop()
			}
		}
		mainApp.mu.RUnlock()

		// Save state before closing
		if err := mainApp.saveState(); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to save state: %v\n", err)
		}

		mainApp.mainWindow.Close()
	})

	mainApp.mainWindow.ShowAndRun()
}

func getDefaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, "Downloads")
}

func (a *App) createUI() {
	a.mainWindow = a.fyneApp.NewWindow("GoTorrent")
	a.mainWindow.Resize(fyne.NewSize(900, 600))

	// Create menu
	menu := a.createMenu()
	a.mainWindow.SetMainMenu(menu)

	// Create toolbar
	toolbar := a.createToolbar()

	// Create torrent list
	a.torrentList = a.createTorrentList()

	// Create details panel
	detailsPanel := a.createDetailsPanel()

	// Layout
	listContainer := container.NewBorder(nil, nil, nil, nil, a.torrentList)
	split := container.NewVSplit(listContainer, detailsPanel)
	split.SetOffset(0.6)

	content := container.NewBorder(toolbar, nil, nil, nil, split)
	a.mainWindow.SetContent(content)

	// Start update loop
	go a.updateLoop()
}

func (a *App) createMenu() *fyne.MainMenu {
	// File menu
	openItem := fyne.NewMenuItem("Open Torrent...", a.onOpenTorrent)

	settingsItem := fyne.NewMenuItem("Settings...", a.onSettings)

	quitItem := fyne.NewMenuItem("Quit", func() {
		a.fyneApp.Quit()
	})

	fileMenu := fyne.NewMenu("File", openItem, fyne.NewMenuItemSeparator(), settingsItem, fyne.NewMenuItemSeparator(), quitItem)

	// Torrent menu
	startItem := fyne.NewMenuItem("Start", a.onStart)
	stopItem := fyne.NewMenuItem("Stop", a.onStop)
	removeItem := fyne.NewMenuItem("Remove", a.onRemove)

	torrentMenu := fyne.NewMenu("Torrent", startItem, stopItem, fyne.NewMenuItemSeparator(), removeItem)

	// Help menu
	aboutItem := fyne.NewMenuItem("About", a.onAbout)
	helpMenu := fyne.NewMenu("Help", aboutItem)

	return fyne.NewMainMenu(fileMenu, torrentMenu, helpMenu)
}

func (a *App) createToolbar() *fyne.Container {
	addBtn := widget.NewButtonWithIcon("Add Torrent", theme.ContentAddIcon(), a.onOpenTorrent)
	startBtn := widget.NewButtonWithIcon("Start", theme.MediaPlayIcon(), a.onStart)
	stopBtn := widget.NewButtonWithIcon("Stop", theme.MediaStopIcon(), a.onStop)
	removeBtn := widget.NewButtonWithIcon("Remove", theme.DeleteIcon(), a.onRemove)

	return container.NewHBox(
		addBtn,
		widget.NewSeparator(),
		startBtn,
		stopBtn,
		widget.NewSeparator(),
		removeBtn,
		layout.NewSpacer(),
	)
}

func (a *App) createTorrentList() *widget.List {
	list := widget.NewList(
		func() int {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return len(a.torrents)
		},
		func() fyne.CanvasObject {
			return container.NewVBox(
				widget.NewLabel("Torrent Name"),
				container.NewHBox(
					widget.NewProgressBar(),
					widget.NewLabel("0%"),
				),
				widget.NewLabel("Status: Stopped"),
			)
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			a.mu.RLock()
			defer a.mu.RUnlock()

			if id >= len(a.torrents) {
				return
			}

			entry := a.torrents[id]
			vbox := obj.(*fyne.Container)

			nameLabel := vbox.Objects[0].(*widget.Label)
			nameLabel.SetText(entry.MetaInfo.Info.Name)

			progressBox := vbox.Objects[1].(*fyne.Container)
			progressBar := progressBox.Objects[0].(*widget.ProgressBar)
			percentLabel := progressBox.Objects[1].(*widget.Label)

			progressBar.SetValue(entry.Progress / 100)
			percentLabel.SetText(fmt.Sprintf("%.1f%%", entry.Progress))

			statusLabel := vbox.Objects[2].(*widget.Label)
			statusLabel.SetText("Status: " + entry.Status)
		},
	)

	// Handle selection
	list.OnSelected = func(id widget.ListItemID) {
		a.mu.Lock()
		a.selectedID = id
		a.mu.Unlock()
	}

	list.OnUnselected = func(id widget.ListItemID) {
		a.mu.Lock()
		if a.selectedID == id {
			a.selectedID = -1
		}
		a.mu.Unlock()
	}

	return list
}

func (a *App) createDetailsPanel() *fyne.Container {
	a.progressBar = widget.NewProgressBar()
	a.statusLabel = widget.NewLabel("Status: No torrent selected")
	a.downloadLabel = widget.NewLabel("Downloaded: 0 B")
	a.uploadLabel = widget.NewLabel("Uploaded: 0 B")
	a.peersLabel = widget.NewLabel("Peers: 0")
	a.speedLabel = widget.NewLabel("Speed: ↓ 0 B/s | ↑ 0 B/s")
	a.dhtLabel = widget.NewLabel("DHT: 0 nodes")

	// Tracker list
	a.trackerList = widget.NewList(
		func() int {
			entry := a.getSelectedEntry()
			if entry == nil {
				return 0
			}
			return len(entry.Client.Trackers())
		},
		func() fyne.CanvasObject {
			return container.NewHBox(
				widget.NewLabel("Tracker URL                                    "),
				widget.NewLabel("Status"),
				widget.NewLabel("Seeds"),
				widget.NewLabel("Peers"),
			)
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			entry := a.getSelectedEntry()
			if entry == nil {
				return
			}
			trackers := entry.Client.Trackers()
			if id >= len(trackers) {
				return
			}
			t := trackers[id]

			hbox := obj.(*fyne.Container)
			urlLabel := hbox.Objects[0].(*widget.Label)
			statusLabel := hbox.Objects[1].(*widget.Label)
			seedsLabel := hbox.Objects[2].(*widget.Label)
			peersLabel := hbox.Objects[3].(*widget.Label)

			// Truncate URL if too long
			url := t.URL
			if len(url) > 45 {
				url = url[:42] + "..."
			}
			urlLabel.SetText(url)
			statusLabel.SetText(t.LastStatus)
			seedsLabel.SetText(fmt.Sprintf("%d", t.Seeders))
			peersLabel.SetText(fmt.Sprintf("%d", t.PeersFound))
		},
	)

	// Handle tracker selection
	a.trackerList.OnSelected = func(id widget.ListItemID) {
		a.mu.Lock()
		a.selectedTrackerID = id
		a.mu.Unlock()
	}

	a.trackerList.OnUnselected = func(id widget.ListItemID) {
		a.mu.Lock()
		if a.selectedTrackerID == id {
			a.selectedTrackerID = -1
		}
		a.mu.Unlock()
	}

	// Tracker buttons
	addTrackerBtn := widget.NewButton("Add", a.onAddTracker)
	removeTrackerBtn := widget.NewButton("Remove", a.onRemoveTracker)
	trackerButtons := container.NewHBox(addTrackerBtn, removeTrackerBtn, layout.NewSpacer())

	// Stats card
	statsCard := widget.NewCard("Transfer", "",
		container.NewVBox(
			a.progressBar,
			widget.NewSeparator(),
			container.NewGridWithColumns(2,
				a.statusLabel,
				a.peersLabel,
				a.downloadLabel,
				a.uploadLabel,
				a.speedLabel,
				a.dhtLabel,
			),
		),
	)

	// Tracker card
	trackerCard := widget.NewCard("Trackers", "",
		container.NewBorder(nil, trackerButtons, nil, nil, a.trackerList),
	)

	// Create tabs for details
	detailsTabs := container.NewAppTabs(
		container.NewTabItem("Transfer", statsCard),
		container.NewTabItem("Trackers", trackerCard),
	)

	return container.NewPadded(detailsTabs)
}

func (a *App) onAddTracker() {
	entry := a.getSelectedEntry()
	if entry == nil {
		dialog.ShowInformation("No Selection", "Please select a torrent first", a.mainWindow)
		return
	}

	urlEntry := widget.NewEntry()
	urlEntry.SetPlaceHolder("http://tracker.example.com:6969/announce")

	dialog.ShowForm("Add Tracker", "Add", "Cancel",
		[]*widget.FormItem{
			widget.NewFormItem("Tracker URL", urlEntry),
		},
		func(ok bool) {
			if ok && urlEntry.Text != "" {
				entry.Client.AddTracker(urlEntry.Text)
				a.trackerList.Refresh()
			}
		},
		a.mainWindow)
}

func (a *App) onRemoveTracker() {
	entry := a.getSelectedEntry()
	if entry == nil {
		dialog.ShowInformation("No Selection", "Please select a torrent first", a.mainWindow)
		return
	}

	a.mu.RLock()
	selectedTracker := a.selectedTrackerID
	a.mu.RUnlock()

	trackers := entry.Client.Trackers()
	if selectedTracker < 0 || selectedTracker >= len(trackers) {
		dialog.ShowInformation("No Selection", "Please select a tracker to remove", a.mainWindow)
		return
	}

	t := trackers[selectedTracker]
	dialog.ShowConfirm("Remove Tracker",
		fmt.Sprintf("Remove tracker:\n%s?", t.URL),
		func(ok bool) {
			if ok {
				entry.Client.RemoveTracker(t.URL)
				a.mu.Lock()
				a.selectedTrackerID = -1
				a.mu.Unlock()
				a.trackerList.Refresh()
			}
		},
		a.mainWindow)
}

func (a *App) onOpenTorrent() {
	dialog.ShowFileOpen(func(reader fyne.URIReadCloser, err error) {
		if err != nil {
			dialog.ShowError(err, a.mainWindow)
			return
		}
		if reader == nil {
			return
		}
		defer reader.Close()

		path := reader.URI().Path()
		a.addTorrent(path)
	}, a.mainWindow)
}

func (a *App) addTorrent(path string) {
	mi, err := metainfo.LoadFromFile(path)
	if err != nil {
		dialog.ShowError(fmt.Errorf("failed to load torrent: %w", err), a.mainWindow)
		return
	}

	// Check if this torrent is already added (by info hash)
	a.mu.RLock()
	for _, existing := range a.torrents {
		if existing.MetaInfo.InfoHash == mi.InfoHash {
			a.mu.RUnlock()
			dialog.ShowInformation("Already Added", "This torrent is already in the list", a.mainWindow)
			return
		}
	}
	a.mu.RUnlock()

	// Copy torrent file to data directory for persistence
	torrentFile, err := copyTorrentFile(path)
	if err != nil {
		dialog.ShowError(fmt.Errorf("failed to save torrent file: %w", err), a.mainWindow)
		return
	}

	cfg := client.DefaultConfig()
	cfg.DownloadDir = a.settings.DownloadDir
	cfg.Port = uint16(a.settings.Port)
	cfg.MaxConnections = a.settings.MaxConnections
	cfg.MaxDownloadRate = a.settings.MaxDownloadRate
	cfg.MaxUploadRate = a.settings.MaxUploadRate
	cfg.EnableDHT = a.settings.EnableDHT
	cfg.EnablePEX = a.settings.EnablePEX
	cfg.EnableLPD = a.settings.EnableLPD
	cfg.Encryption = client.EncryptionMode(a.settings.Encryption)
	cfg.BlocklistPath = a.settings.BlocklistPath
	cfg.BlocklistURL = a.settings.BlocklistURL
	cfg.ResumeDataPath = getResumeDataPath(mi.InfoHash)

	c := client.New(mi, cfg)

	// Load any existing resume data
	if err := c.LoadResumeData(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to load resume data: %v\n", err)
	}

	entry := &TorrentEntry{
		Client:      c,
		MetaInfo:    mi,
		Progress:    c.Stats().Progress, // Get actual progress from loaded resume data
		Status:      "Stopped",
		TorrentFile: torrentFile,
		AddedTime:   time.Now().Unix(),
	}

	a.mu.Lock()
	a.torrents = append(a.torrents, entry)
	a.mu.Unlock()

	// Auto-save state after adding
	go a.saveState()

	a.torrentList.Refresh()

	dialog.ShowInformation("Torrent Added",
		fmt.Sprintf("Added: %s\nSize: %s", mi.Info.Name, formatBytes(mi.Info.TotalLength())),
		a.mainWindow)
}

func (a *App) getSelectedEntry() *TorrentEntry {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if a.selectedID < 0 || a.selectedID >= len(a.torrents) {
		return nil
	}
	return a.torrents[a.selectedID]
}

func (a *App) onStart() {
	entry := a.getSelectedEntry()
	if entry == nil {
		dialog.ShowInformation("No Selection", "Please select a torrent first", a.mainWindow)
		return
	}

	entry.Status = "Starting"
	entry.Client.OnStateChange = func(state client.State) {
		entry.Status = state.String()
	}
	entry.Client.OnProgress = func(stats client.Stats) {
		entry.Progress = stats.Progress
	}

	if err := entry.Client.Start(); err != nil {
		dialog.ShowError(err, a.mainWindow)
		entry.Status = "Error"
		return
	}
}

func (a *App) onStop() {
	entry := a.getSelectedEntry()
	if entry == nil {
		dialog.ShowInformation("No Selection", "Please select a torrent first", a.mainWindow)
		return
	}

	entry.Client.Stop()
	entry.Status = "Stopped"
}

func (a *App) onRemove() {
	a.mu.Lock()
	id := a.selectedID
	if id < 0 || id >= len(a.torrents) {
		a.mu.Unlock()
		dialog.ShowInformation("No Selection", "Please select a torrent first", a.mainWindow)
		return
	}

	entry := a.torrents[id]
	entry.Client.Stop()

	// Remove the stored torrent file
	if entry.TorrentFile != "" {
		os.Remove(entry.TorrentFile)
	}

	// Remove the resume data file
	resumePath := getResumeDataPath(entry.MetaInfo.InfoHash)
	os.Remove(resumePath)

	// Remove from list
	a.torrents = append(a.torrents[:id], a.torrents[id+1:]...)
	a.selectedID = -1
	a.mu.Unlock()

	// Auto-save state after removing
	go a.saveState()

	a.torrentList.Refresh()
}

func (a *App) onSettings() {
	// Create a new settings window
	settingsWindow := a.fyneApp.NewWindow("Settings")
	settingsWindow.Resize(fyne.NewSize(600, 500))

	// === General Tab ===
	downloadDirEntry := widget.NewEntry()
	downloadDirEntry.SetText(a.settings.DownloadDir)
	downloadDirEntry.SetMinRowsVisible(1)

	browseBtn := widget.NewButton("Browse...", func() {
		dialog.ShowFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}
			downloadDirEntry.SetText(uri.Path())
		}, settingsWindow)
	})

	downloadDirBox := container.NewBorder(nil, nil, nil, browseBtn, downloadDirEntry)

	generalTab := container.NewVBox(
		widget.NewCard("Downloads", "", container.NewVBox(
			widget.NewForm(
				widget.NewFormItem("Download Directory", downloadDirBox),
			),
		)),
	)

	// === Network Tab ===
	portEntry := widget.NewEntry()
	portEntry.SetText(fmt.Sprintf("%d", a.settings.Port))

	maxConnsEntry := widget.NewEntry()
	maxConnsEntry.SetText(fmt.Sprintf("%d", a.settings.MaxConnections))

	downloadRateEntry := widget.NewEntry()
	if a.settings.MaxDownloadRate > 0 {
		downloadRateEntry.SetText(fmt.Sprintf("%d", a.settings.MaxDownloadRate/1024))
	} else {
		downloadRateEntry.SetText("0")
	}
	downloadRateEntry.SetPlaceHolder("0 = Unlimited")

	uploadRateEntry := widget.NewEntry()
	if a.settings.MaxUploadRate > 0 {
		uploadRateEntry.SetText(fmt.Sprintf("%d", a.settings.MaxUploadRate/1024))
	} else {
		uploadRateEntry.SetText("0")
	}
	uploadRateEntry.SetPlaceHolder("0 = Unlimited")

	networkTab := container.NewVBox(
		widget.NewCard("Connection", "", container.NewVBox(
			widget.NewForm(
				widget.NewFormItem("Listen Port", portEntry),
				widget.NewFormItem("Max Connections", maxConnsEntry),
			),
		)),
		widget.NewCard("Bandwidth Limits (KB/s)", "", container.NewVBox(
			widget.NewForm(
				widget.NewFormItem("Download Limit", downloadRateEntry),
				widget.NewFormItem("Upload Limit", uploadRateEntry),
			),
		)),
	)

	// === Protocol Tab ===
	enableDHT := widget.NewCheck("Enable DHT (Distributed Hash Table)", nil)
	enableDHT.SetChecked(a.settings.EnableDHT)

	enablePEX := widget.NewCheck("Enable PEX (Peer Exchange)", nil)
	enablePEX.SetChecked(a.settings.EnablePEX)

	enableLPD := widget.NewCheck("Enable LPD (Local Peer Discovery)", nil)
	enableLPD.SetChecked(a.settings.EnableLPD)

	encryptionSelect := widget.NewSelect([]string{"Disabled", "Preferred", "Required"}, nil)
	encryptionSelect.SetSelectedIndex(a.settings.Encryption)

	protocolTab := container.NewVBox(
		widget.NewCard("Peer Discovery", "", container.NewVBox(
			enableDHT,
			enablePEX,
			enableLPD,
		)),
		widget.NewCard("Encryption", "", container.NewVBox(
			widget.NewForm(
				widget.NewFormItem("Encryption Mode", encryptionSelect),
			),
			widget.NewLabel("Preferred: Use encryption when available\nRequired: Only connect to encrypted peers"),
		)),
	)

	// === Security Tab ===
	blocklistPathEntry := widget.NewEntry()
	blocklistPathEntry.SetText(a.settings.BlocklistPath)
	blocklistPathEntry.SetPlaceHolder("/path/to/blocklist.txt")

	blocklistBrowseBtn := widget.NewButton("Browse...", func() {
		dialog.ShowFileOpen(func(reader fyne.URIReadCloser, err error) {
			if err != nil || reader == nil {
				return
			}
			defer reader.Close()
			blocklistPathEntry.SetText(reader.URI().Path())
		}, settingsWindow)
	})

	blocklistURLEntry := widget.NewEntry()
	blocklistURLEntry.SetText(a.settings.BlocklistURL)
	blocklistURLEntry.SetPlaceHolder("https://example.com/blocklist.gz")

	securityTab := container.NewVBox(
		widget.NewCard("IP Blocklist", "", container.NewVBox(
			widget.NewLabel("Block connections from known bad IPs.\nSupports P2P, DAT, and CIDR formats."),
			widget.NewSeparator(),
			widget.NewForm(
				widget.NewFormItem("Blocklist File", container.NewBorder(nil, nil, nil, blocklistBrowseBtn, blocklistPathEntry)),
				widget.NewFormItem("Blocklist URL", blocklistURLEntry),
			),
			widget.NewLabel("Leave both empty to disable blocklist."),
		)),
	)

	// Create tabs
	tabs := container.NewAppTabs(
		container.NewTabItem("General", generalTab),
		container.NewTabItem("Network", networkTab),
		container.NewTabItem("Protocol", protocolTab),
		container.NewTabItem("Security", securityTab),
	)

	// Buttons
	saveBtn := widget.NewButton("Save", func() {
		// Parse and save settings
		port := 6881
		fmt.Sscanf(portEntry.Text, "%d", &port)

		maxConns := 50
		fmt.Sscanf(maxConnsEntry.Text, "%d", &maxConns)

		var downloadRate, uploadRate int64
		fmt.Sscanf(downloadRateEntry.Text, "%d", &downloadRate)
		fmt.Sscanf(uploadRateEntry.Text, "%d", &uploadRate)

		a.settings = Settings{
			DownloadDir:     downloadDirEntry.Text,
			Port:            port,
			MaxConnections:  maxConns,
			MaxDownloadRate: downloadRate * 1024,
			MaxUploadRate:   uploadRate * 1024,
			EnableDHT:       enableDHT.Checked,
			EnablePEX:       enablePEX.Checked,
			EnableLPD:       enableLPD.Checked,
			Encryption:      encryptionSelect.SelectedIndex(),
			BlocklistPath:   blocklistPathEntry.Text,
			BlocklistURL:    blocklistURLEntry.Text,
		}

		// Auto-save settings
		go a.saveState()

		settingsWindow.Close()
	})
	saveBtn.Importance = widget.HighImportance

	cancelBtn := widget.NewButton("Cancel", func() {
		settingsWindow.Close()
	})

	buttons := container.NewHBox(
		layout.NewSpacer(),
		cancelBtn,
		saveBtn,
	)

	content := container.NewBorder(nil, buttons, nil, nil, tabs)
	settingsWindow.SetContent(container.NewPadded(content))
	settingsWindow.Show()
}

func (a *App) onAbout() {
	dialog.ShowInformation("About GoTorrent",
		fmt.Sprintf("GoTorrent v%s\n\nA BitTorrent client written in Go\n\nCopyright 2024", version),
		a.mainWindow)
}

func (a *App) updateLoop() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		a.mu.RLock()
		for _, entry := range a.torrents {
			if entry.Client.State() == client.StateDownloading || entry.Client.State() == client.StateSeeding {
				stats := entry.Client.Stats()
				entry.Progress = stats.Progress
				entry.Status = entry.Client.State().String()
			}
		}
		a.mu.RUnlock()

		// Update UI on main thread
		fyne.Do(func() {
			a.torrentList.Refresh()

			// Update details for selected torrent
			a.mu.RLock()
			id := a.selectedID
			if id >= 0 && id < len(a.torrents) {
				entry := a.torrents[id]
				stats := entry.Client.Stats()

				a.progressBar.SetValue(stats.Progress / 100)
				a.statusLabel.SetText("Status: " + entry.Status)
				a.downloadLabel.SetText(fmt.Sprintf("Downloaded: %s", formatBytes(stats.Downloaded)))
				a.uploadLabel.SetText(fmt.Sprintf("Uploaded: %s", formatBytes(stats.Uploaded)))
				a.peersLabel.SetText(fmt.Sprintf("Peers: %d/%d", stats.PeersConnected, stats.PeersTotal))
				a.speedLabel.SetText(fmt.Sprintf("Speed: ↓ %s/s | ↑ %s/s",
					formatBytes(int64(stats.DownloadSpeed)),
					formatBytes(int64(stats.UploadSpeed))))
				a.dhtLabel.SetText(fmt.Sprintf("DHT: %d nodes", stats.DHTNodes))

				// Refresh tracker list
				a.trackerList.Refresh()
			}
			a.mu.RUnlock()
		})
	}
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
