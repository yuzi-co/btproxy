// Command btproxy is an ESPHome-compatible Bluetooth proxy for Linux and Windows: Home Assistant adds it like
// an ESP32 proxy (ESPHome integration, port 6053) and uses the host's Bluetooth adapter through it.
package main

import (
	"cmp"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/yuzi-co/btproxy/internal/api"
	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ble/fake"
	"github.com/yuzi-co/btproxy/internal/logx"
	"github.com/yuzi-co/btproxy/internal/mdns"
	"github.com/yuzi-co/btproxy/internal/netif"
)

// version is set at build time for releases. Reading the module's version instead, for go install, would add
// 64 KB for runtime/debug.
var version = "dev"

// esphomeVersion is the ESPHome release btproxy reports itself as (DeviceInfo and mDNS).
const esphomeVersion = "2026.10.0"

// defaultBackend is the -backend default; winrt makes itself the default on Windows, and a build without BlueZ
// makes kernel the default.
var defaultBackend = "auto"

// backends maps -backend names to constructors; bluez and kernel register themselves on Linux, winrt on Windows.
var backends = map[string]func(adapter string, log *logx.Logger) (ble.Adapter, error){
	"fake": func(name string, _ *logx.Logger) (ble.Adapter, error) {
		return &fake.Adapter{Addr: fakeAddr(name)}, nil
	},
}

// autoBackend picks the backend for -backend auto; set on Linux, the only place with a choice.
var autoBackend func(log *logx.Logger) string

// Flag values the backend constructors read (bluez_linux.go, kernel_linux.go, winrt_windows.go); the settings
// table says which backend each is for. Those only the Linux backends read are in options_linux.go.
var (
	usbReset          bool
	scanPause         bool
	connectRetries    int
	connectRetryDelay time.Duration
)

// setBackendOptions copies the flags the backends read into the variables above, once the settings file is
// applied.
func setBackendOptions(a *app) {
	usbReset = a.boolean("usb-reset")
	scanPause = a.boolean("scan-pause-on-connect")
	connectRetries = a.integer("connect-retries")
	connectRetryDelay = a.duration("connect-retry-delay")
	setLinuxOptions(a)
}

func main() {
	a, err := newApp(flag.NewFlagSet("btproxy", flag.ExitOnError), os.Args[1:])
	setupMain(a) // before the settings file's error: uninstalling must not need it
	if err != nil {
		fatal(a.log, "settings file", "path", a.configPath, "err", err)
	}
	if serviceMain(a) {
		return
	}
	a.run()
}

// run serves the proxy until it stops.
func (a *app) run() {
	log := a.log
	if a.configErr != nil {
		log.Error("settings file", "path", a.configPath, "err", a.configErr)
	}
	listen := a.str("listen")
	oneInstance(log, listen)
	uiPassword, err := uiPassword(a.str("ui-password"), a.str("ui-password-file"), os.Getenv("BTPROXY_UI_PASSWORD"))
	if err != nil {
		fatal(log, "ui password", "err", err)
	}

	scan := map[string]ble.ScanMode{"active": ble.ScanActive, "passive": ble.ScanPassive}
	mode, ok := scan[a.str("scan-mode")]
	if !ok {
		fatal(log, "unknown scan mode", "scan-mode", a.str("scan-mode"))
	}
	key, keys, fixed, err := a.keySetup()
	if err != nil {
		fatal(log, "encryption key", "err", err)
	}
	var setKey func([]byte) error
	switch {
	case keys != nil:
		setKey = a.setKey(keys)
	case fixed != "":
		log.Warn("-encryption-provision is set, but Home Assistant cannot change the key: " + fixed)
	}
	if key != nil && !api.Encryption {
		fatal(log, "encryption key set, but this build has no encryption (built with -tags nonoise)")
	}
	advFilter, err := ble.ParseAdvFilter(a.str("adv-allow"), a.str("adv-deny"), a.boolean("adv-deny-random"))
	if err != nil {
		fatal(log, "advertisement filter", "err", err)
	}
	if err := setAvoidChannels(a.str("avoid-wifi")); err != nil {
		fatal(log, "avoid-wifi", "err", err)
	}
	cparams, err := connParams(a.str("conn-interval"), a.flagValue("conn-latency"),
		a.flagValue("conn-supervision-timeout"), a.str("conn-devices"))
	if err != nil {
		fatal(log, "connection parameters", "err", err)
	}
	backend := a.str("backend")
	if backend == "auto" && autoBackend != nil {
		backend = autoBackend(log)
		a.fs.Set("backend", backend) // the settings page and the sensors go by the flag's value
	}
	newAdapter, ok := backends[backend]
	if !ok {
		fatal(log, "unknown backend", "backend", backend)
	}
	if backend == "kernel" {
		if err := checkBondDir(a.str("bond-dir")); err != nil {
			fatal(log, "bond-dir", "err", err)
		}
	}
	if advFilter != nil {
		log.Info("advertisement filter", "filter", advFilter.String())
	}
	if cparams != nil {
		log.Info("connection parameters", "interval", cparams.IntervalText(), "latency", cparams.Latency,
			"timeout", ble.SupervisionTimeout(cparams.Timeout), "devices", cparams.Devices.String())
	}
	nodes, err := planNodes(a.str("adapter"), listen, a.str("name"), a.str("friendly-name"))
	if err == nil {
		err = poolAllowed(backend, nodes)
	}
	if err != nil {
		fatal(log, "adapters", "err", err)
	}
	// The update entity, one source for every node; nil (an interface without a value) leaves it out.
	var updates api.UpdateSource
	var updr *updater
	if updateWanted(version, a.boolean("update-check")) { // before the source, which reads the package lists
		if src, ok := platformUpdateSource(); ok {
			updr = newUpdater(version, src, log)
			updates = updr
		}
	}
	go warnPorts(log, listen+","+a.str("metrics")) // runs netsh on Windows: not in the way of the start
	btMAC, err := parseBTMAC(a.str("bt-mac"))
	if err != nil {
		fatal(log, "bt-mac", "err", err)
	}
	macs := map[string]string{}
	served := make(chan error, len(nodes))
	for i, n := range nodes {
		adapter, slots, err := openNode(n, newAdapter, a.integer("connections"), log)
		if err != nil && i > 0 {
			// A missing extra adapter must not take the others down; restart the proxy once it is back.
			log.Error("open adapter, not serving it", "adapter", n.adapter, "err", err)
			continue
		} else if err != nil {
			fatal(log, "open adapter", "adapter", n.adapter, "err", err)
		}
		m := a.str("mac")
		if i > 0 {
			m = ble.FormatMAC(adapter.MAC()) // the first keeps the unique id it had with one adapter
		} else if m == "" {
			m = hostMAC(adapter)
		}
		if other, dup := macs[m]; dup {
			fatal(log, "two adapters with the same MAC", "mac", m, "adapters", other+","+n.adapter)
		}
		macs[m] = n.adapter
		nodeParams := cparams
		if _, ok := ble.CanSetConnParams(adapter); !ok && nodeParams != nil {
			log.Warn("-conn-interval is set, but this backend cannot change connection parameters here",
				"adapter", n.adapter)
			nodeParams = nil
		}
		var bt uint64 // reported instead of the adapter's address
		switch {
		case i == 0:
			bt = btMAC // like -mac, the first only; further adapters report their own
			if bt == 0 && adapter.MAC() == 0 {
				log.Warn("adapter has no Bluetooth address; set -bt-mac, as Home Assistant tells proxies apart by it",
					"adapter", n.adapter)
			}
		case adapter.MAC() == 0:
			log.Warn("extra adapter has no Bluetooth address, and -bt-mac sets the first adapter's only; "+
				"its address is also its unique id, so a second such adapter stops the proxy", "adapter", n.adapter)
		}

		// serve starts the API on l. A blocked port leaves it to a goroutine that waits for the port, while
		// the other nodes, the settings page and the tray come up and say why the API is missing.
		serve := func(l net.Listener) {
			if key == nil && !loopbackAddr(l.Addr().String()) {
				log.Warn(notEncryptedWarning, "listen", l.Addr().String())
			}
			log.Info("btproxy started", "version", version, "listen", l.Addr().String(), "name", n.name,
				"adapter", n.adapter, "bt_mac", ble.FormatMAC(cmp.Or(bt, adapter.MAC())), "connections", slots, "encryption", key != nil)
			if a.boolean("mdns") {
				if r := startMDNS(log, n.name, n.friendly, m, l.Addr().(*net.TCPAddr).Port, a.str("mdns-iface"), key != nil); r != nil {
					a.mu.Lock()
					a.responders = append(a.responders, r)
					a.mu.Unlock()
				}
			}
			nlog := log
			if len(nodes) > 1 {
				nlog = log.With("node", n.name)
			}
			adv := startAdv(nlog, adapter, a.boolean("ble-adv"), len(key) > 0)
			srv := api.NewServer(api.Config{
				Name: n.name, FriendlyName: n.friendly, MAC: m, BTMAC: bt, SuggestedArea: a.str("area"),
				Version: esphomeVersion, ProjectVersion: version, MaxConnections: slots, ScanMode: mode,
				Logs: a.logs, Backend: backend, Adapter: n.adapter,
				EncryptionKey: key, SetKey: setKey, AdvFilter: advFilter, Adv: adv, ConnParams: nodeParams,
				Update:       updates,
				Restart:      func() { a.stop("restart requested through the API", true) },
				HideControls: !a.boolean("ha-controls"),
				LastProblem: func() string {
					line, _ := a.problems.lastProblem()
					return line
				},
			}, adapter, nlog)
			a.addNode(i, n.name, adapter, l, srv)
			go func() { served <- srv.Serve(l) }()
		}
		switch l, err := net.Listen("tcp", n.listen); {
		case err == nil:
			serve(l)
		case listenRetryable(err):
			go func() { serve(a.listenBlocked(n.name, n.listen, err)) }()
		default:
			args := []any{"adapter", n.adapter, "err", err}
			if hint := listenHint(err, n.listen); hint != "" {
				args = append(args, "hint", hint)
			}
			fatal(log, "listen", args...)
		}
	}
	if updr != nil {
		updr.onChange = func() {
			for _, s := range a.servers() {
				s.PushStates()
			}
		}
		go updr.run(nil) // until the process ends
	}
	if err := a.startUI(a.str("ui"), uiPassword, tokenLogin); err != nil {
		fatal(log, "settings page", "err", err)
	}
	if addr := a.str("metrics"); addr != "" {
		if err := a.startMetrics(addr, backend); err != nil {
			log.Error("metrics not served", "listen", addr, "err", err) // optional: the proxy serves on
		}
	}
	if path := a.str("status-file"); path != "" {
		a.startStatusFile(path)
	}
	go a.stopOnSignal()
	startTray(a)
	fatal(log, "serve", "err", <-served)
}

// startMDNS advertises the API like an ESPHome device. A failure only disables discovery and returns nil.
func startMDNS(log *logx.Logger, name, friendly, mac string, port int, ifaces string, encrypted bool) *mdns.Responder {
	var names []string
	for _, n := range strings.Split(ifaces, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	// TXT keys as ESPHome's mdns component sends them; Home Assistant matches mac (lower case hex, no
	// separators) against the unique id of the existing entry, which comes from DeviceInfo's MAC.
	txt := []string{
		"friendly_name=" + friendly,
		"version=" + esphomeVersion,
		"mac=" + strings.ToLower(strings.NewReplacer(":", "", "-", "").Replace(mac)),
		"platform=" + runtime.GOOS,
		"board=" + runtime.GOARCH,
		"network=ethernet",
		"project_name=yuzi.btproxy", // as DeviceInfo reports it
		"project_version=" + version,
	}
	if encrypted {
		txt = append(txt, "api_encryption="+api.NoiseProtocol)
	}
	r, err := mdns.Start(mdns.Config{Name: mdns.Label(name), Port: port, TXT: txt, Ifaces: names}, log)
	if err != nil {
		log.Warn("mdns disabled", "name", name, "err", err)
		return nil
	}
	return r
}

// stopOnSignal stops the proxy on SIGINT or SIGTERM the way the settings page and the tray icon do: the mDNS
// advertisements are withdrawn and the tray icon removed.
func (a *app) stopOnSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	a.stop("signal "+(<-sig).String(), false)
}

// encryptionKey decodes the API key from the flag, the key file or the environment, in that order of
// preference. No key means a plaintext API. With missingOK, a key file that is missing or empty holds no key
// yet, rather than being an error.
func encryptionKey(flagValue, file, env string, missingOK bool) ([]byte, error) {
	if flagValue != "" && file != "" {
		return nil, errors.New("-encryption-key and -encryption-key-file are both set")
	}
	s := flagValue
	if file != "" {
		b, err := os.ReadFile(file)
		switch {
		case missingOK && errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		}
		if s = strings.TrimSpace(string(b)); s == "" && !missingOK {
			return nil, fmt.Errorf("%s is empty", file)
		}
	}
	if s == "" {
		s = env
	}
	if s = strings.TrimSpace(s); s == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(key) != 32 {
		return nil, errors.New("not base64 of 32 bytes") // the key itself stays out of the log
	}
	return key, nil
}

// hostMAC picks the first up, non-loopback interface with a hardware address; the adapter MAC is the fallback.
func hostMAC(a ble.Adapter) string {
	ifs, _ := net.Interfaces()
	var virtual net.HardwareAddr
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || len(i.HardwareAddr) != 6 {
			continue
		}
		if !netif.VirtualMAC(i.HardwareAddr) {
			return strings.ToUpper(i.HardwareAddr.String())
		}
		if virtual == nil {
			virtual = i.HardwareAddr
		}
	}
	if virtual != nil {
		return strings.ToUpper(virtual.String())
	}
	return ble.FormatMAC(a.MAC())
}

func fatal(log *logx.Logger, msg string, args ...any) {
	log.Error(msg, args...)
	platformFatal(msg, args)
	fmt.Fprintln(os.Stderr, "exiting")
	os.Exit(1)
}
