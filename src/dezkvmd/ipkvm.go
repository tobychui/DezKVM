package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/activity"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm"
	"imuslab.com/dezkvm/dezkvmd/mod/events"
	"imuslab.com/dezkvm/dezkvmd/mod/isostore"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/logger"
	"imuslab.com/dezkvm/dezkvmd/mod/roothelper"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/thumbnails"
)

const (
	// shutdownTimeout is the max time allowed for a graceful shutdown before force exit
	shutdownTimeout = 5 * time.Second
	// databaseTimeout is how long the service waits for a dezkvmd that is
	// still shutting down
	databaseTimeout = 10 * time.Second
)

var (
	dezkvmManager *dezkvm.DezkVM
	webServer     *server
	authManager   *auth.AuthManager
	systemLogger  *logger.Logger
	systemDB      *db.DB
	settingsStore *settings.Store
	eventHub      *events.Hub
	jobManager    *jobs.Manager
	isoManager    *isostore.Manager
	thumbRenderer *thumbnails.RenderHandler

	rootHelper = roothelper.New(MOUNT_PATH)
)

// openStores opens the settings file with the host settings and the users.
func openStores(timeout time.Duration) error {
	var err error
	if systemDB, err = db.Open(DB_FILE_PATH, timeout); err != nil {
		return err
	}
	if settingsStore, err = settings.New(systemDB); err != nil {
		return err
	}
	systemLogger = logger.NewLogger(logger.WithLogLevel(logger.InfoLevel))
	authManager, err = auth.NewAuthManager(auth.Options{DB: systemDB, Log: systemLogger.Info})
	return err
}

func runService() error {
	err := openStores(databaseTimeout)
	if errors.Is(err, db.ErrInUse) {
		return errors.New("another dezkvmd is already running")
	}
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", DB_FILE_PATH, err)
	}

	if err := openTerminals(); err != nil {
		return fmt.Errorf("failed to load the settings of the terminal: %w", err)
	}

	// Initialize the ISO / disk-image library
	eventHub = events.NewHub()
	isoManager, err = isostore.NewManager(ISO_STORE_PATH, libraryChanged)
	if err != nil {
		return fmt.Errorf("failed to initialize ISO store: %w", err)
	}

	// Initialize the thumbnail renderer. Previews are cached under
	// ./thumb/{storage_uuid}/{relative_path}.jpg
	thumbRenderer = thumbnails.NewRenderHandler(THUMB_CACHE_PATH)

	openMachineFile()

	// Port units may come and go at any time from here on
	if activityLog, err = activity.Open(systemDB, eventHub); err != nil {
		return fmt.Errorf("failed to load the activity log: %w", err)
	}
	jobManager = jobs.New(eventHub)
	dezkvmManager = dezkvm.NewKvmHostInstance(dezkvm.RuntimeOptions{Settings: settingsStore, Events: eventHub, Jobs: jobManager, Root: rootHelper, Machine: machineFile})
	if err := startAgents(); err != nil {
		return fmt.Errorf("failed to load the webhooks: %w", err)
	}

	if hostCertificate, err = loadCertificate(CONFIG_PATH); err != nil {
		return err
	}
	go hostCertificate.keepFresh()
	webServer = newServer(newHandler(), hostCertificate)
	port := settingsStore.Host().Port
	if *webPort != 0 {
		port = *webPort
	}
	if err := webServer.listen(port); err != nil {
		return err
	}
	log.Printf("Listening on https://localhost:%d\n", port)

	if !authManager.HasAdmin() {
		log.Println("This host is not set up yet. Open the page above in a browser to create the first user.")
	}

	dezkvmManager.Start()

	stop := make(chan os.Signal, 2)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	var ended error
	select {
	case err := <-webServer.failed:
		return err
	case <-stop:
		log.Println("Shutting down DezKVM... (press Ctrl+C again to force quit)")
	case <-restart:
		log.Println("Restarting DezKVM...")
		ended = errRestart
	}

	// Closing CDC ACM serial ports can hang in the kernel. Never let that
	// keep the process (and its open ports) alive, otherwise the next
	// dezkvmd instance will fight it over the serial devices.
	go func() {
		select {
		case <-stop:
			log.Println("Second interrupt received, forcing exit")
		case <-time.After(shutdownTimeout):
			log.Printf("Shutdown did not finish within %v, forcing exit", shutdownTimeout)
		}
		os.Exit(1)
	}()
	terminals.Close()
	scriptServer.Close()
	jobManager.Close()
	isoManager.Close()
	dezkvmManager.Close()
	fileNotes.writeAll()
	activityLog.Close()
	systemDB.Close()
	log.Println("Shutdown complete.")
	return ended
}

// newHandler puts all routes behind the checks in security.go.
func newHandler() http.Handler {
	mux := http.NewServeMux()
	handle_root_routing(mux)
	register_auth_apis(mux)
	register_settings_apis(mux)
	register_ipkvm_apis(mux)
	register_event_apis(mux)
	register_terminal_apis(mux)
	register_maintenance_apis(mux)
	register_user_apis(mux)
	register_agent_apis(mux)
	register_developer_apis(mux)
	return secured(mux)
}

const setupPage = "/setup.html"

// These can be opened without a login
var openPaths = []string{"/login.html", "/forgot-password.html", "/img/", "/js/", "/css/", "/vendor/", "/favicon.png"}

func request_url_allow_unauthenticated(r *http.Request) bool {
	for _, p := range openPaths {
		if strings.HasPrefix(r.URL.Path, p) {
			return true
		}
	}
	return false
}

// pageRedirect returns where the browser has to go instead, "" if it may have
// the requested page.
func pageRedirect(r *http.Request) string {
	isAsset := request_url_allow_unauthenticated(r) && !strings.HasSuffix(r.URL.Path, ".html")
	switch {
	case isAsset:
		return ""
	case !authManager.HasAdmin():
		if r.URL.Path != setupPage {
			return setupPage // nobody can log in yet
		}
		return ""
	case r.URL.Path == setupPage:
		return "/"
	case !request_url_allow_unauthenticated(r) && !authManager.UserIsLoggedIn(r):
		return "/login.html"
	}
	return ""
}

func handle_root_routing(mux *http.ServeMux) {
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Always revalidate: without this, browsers keep running cached
		// copies of the frontend scripts for hours after an update
		w.Header().Set("Cache-Control", "no-cache")
		if to := pageRedirect(r); to != "" {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
			return
		}

		name := path.Clean("/" + r.URL.Path)
		if name == "/" {
			name = "/index.html"
		}
		file, err := webfs.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".html") {
			content, err := io.ReadAll(file)
			if err != nil {
				http.Error(w, "the page cannot be read", http.StatusInternalServerError)
				return
			}
			// The theme is part of the page, or it would flash up white first
			host := settingsStore.Host()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			strings.NewReplacer("{{.pageTheme}}", host.PageTheme, "{{.viewerTheme}}", host.ViewerTheme).
				WriteString(w, string(content))
			return
		}
		// Serve static files (img, js, css, etc.)
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
}
