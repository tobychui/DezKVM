package main

import (
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
	"imuslab.com/dezkvm/dezkvmd/mod/roothelper"
)

const (
	DEFAULT_DEV_MODE = true
	CONFIG_PATH      = "./config"
	DB_FILE_PATH     = CONFIG_PATH + "/dezkvm.db"
	ISO_STORE_PATH   = "./isostore"
	THUMB_CACHE_PATH = "./thumb"
	MOUNT_PATH       = "./mnt"

	machineFileName   = "machine.json"
	MACHINE_FILE_PATH = CONFIG_PATH + "/" + machineFileName
)

var (
	developent = flag.Bool("dev", DEFAULT_DEV_MODE, "Serve the web page from ./www instead of the copy inside the program")
	mode       = flag.String("mode", "ipkvm", "Mode of operation: ipkvm, helper, setpw, cfgchip, updateprop, getchipcfg or debug")
	tool       = flag.String("tool", "", "Run debug tool, must be used with -mode=debug")
	webPort    = flag.Int("port", 0, "HTTPS port, wins over the port in the host settings")
	userName   = flag.String("user", "", "User whose password -mode=setpw sets, the first admin if empty")
	chipDevice = flag.String("device", "/dev/ttyUSB0", "Serial device of the keyboard chip for cfgchip, updateprop and getchipcfg")
	chipBaud   = flag.Int("baud", 0, "Baud rate the keyboard chip runs at now (default 9600 for cfgchip, 115200 otherwise)")
)

/* Web Server Static Files */
//go:embed www
var embeddedFiles embed.FS
var webfs http.FileSystem = http.Dir("./www")

func main() {
	flag.Parse()
	if !*developent {
		// Embed the ./www folder and trim the prefix
		subFS, err := fs.Sub(embeddedFiles, "www")
		if err != nil {
			log.Fatal(err)
		}
		webfs = http.FS(subFS)
	}
	if *mode == "helper" {
		// Does what needs root for a service that runs without it
		if err := roothelper.Serve(MOUNT_PATH); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(CONFIG_PATH, 0750); err != nil {
		log.Fatal("Failed to create config folder: ", err)
	}

	var err error
	switch *mode {
	case "ipkvm":
		if err = run_dependency_precheck(); err == nil && startAfterReset() {
			err = runService()
		}
		if errors.Is(err, errRestart) {
			err = startAgain()
		}
	case "setpw":
		err = setPasswordMode()
	case "cfgchip":
		err = configureChip(*chipDevice, *chipBaud)
	case "updateprop":
		err = updateChipProperties(*chipDevice, *chipBaud)
	case "getchipcfg":
		err = printChipConfiguration(*chipDevice, *chipBaud)
	case "debug":
		err = handle_debug_tool()
	default:
		err = fmt.Errorf("unknown mode %q, supported are: ipkvm, helper, setpw, cfgchip, updateprop, getchipcfg, debug", *mode)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// setPasswordMode sets a password in the terminal, for a forgotten password
// or a host without a browser.
func setPasswordMode() error {
	err := openStores(time.Second)
	if errors.Is(err, db.ErrInUse) {
		return errors.New("dezkvmd is running. Stop it first, or change the password in the web page under Your account")
	}
	if err != nil {
		return err
	}
	defer systemDB.Close()

	password, err := readNewPassword(os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	name, err := authManager.SetPassword(*userName, password)
	if err != nil {
		return err
	}
	fmt.Printf("Password set. The user name is %q.\n", name)
	return nil
}
