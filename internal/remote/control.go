package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Dunky13/agent-job-queue/internal/appservices"
	"github.com/Dunky13/agent-job-queue/internal/backend"
	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
	"github.com/Dunky13/agent-job-queue/internal/census"
	"github.com/Dunky13/agent-job-queue/internal/lifeline"
	"github.com/Dunky13/agent-job-queue/internal/paths"
	"github.com/Dunky13/agent-job-queue/internal/selfexec"
	"github.com/Dunky13/agent-job-queue/internal/trustedexec"
	"golang.org/x/crypto/bcrypt"
)

const toolPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
const fixtureToolPath = "/usr/bin:/bin:/usr/sbin:/sbin"
const label = "io.went.agent-remote"
const username = "agent"
const defaultPort = 8743
const remoteUsage = "Usage: agent-remote status [--json] [--check-firewall] | configure | enable | disable | serve | version --build"

// Settings is the durable, backwards-compatible remote configuration. Passwords
// use bcrypt hashes and are never accepted through command line arguments.
type Settings struct {
	Enabled       bool                   `json:"enabled"`
	Username      string                 `json:"username"`
	Port          int                    `json:"port"`
	Hosts         []string               `json:"hosts"`
	PasswordHash  string                 `json:"password_hash"`
	SecretKey     string                 `json:"secret_key"`
	AuthAdmission *AuthAdmissionSettings `json:"auth_admission,omitempty"`
}

type remotePaths struct {
	testing, installTesting                                                                 bool
	state, config, plist, socket, pid, gatewayConfig, certificate, log, errorFile, children string
	home, managedApp, managedCandidate                                                      string
	// firewallFile keeps what the host firewall's advice was when access was enabled or last checked, so a status read runs no tool.
	firewallFile string
	// appOwned is a Linux or Windows install: the app supervises `agent-remote serve` as its child (ADR 0016 allows no user unit; on
	// Windows ADR 0015 and 0017 give the app the process groups and no service registration),
	// so there is no launch registration to make or to take back. Never set in test mode.
	appOwned bool
}

// appStartsService is true where the app, not a launch registration, starts the service once enable has recorded the choice.
func (p remotePaths) appStartsService() bool { return p.managedApp != "" || p.appOwned }

// refuseTestMode fails closed: a published Linux build never moves its state, settings and tools to a test mode's, whoever set the
// variables that ask for it. Only the Linux build links `published` (scripts/build-linux.sh): the Mac's and Windows' release
// `agent-remote` is still run in test mode by the release smoke tests, so they are not refused here.
func refuseTestMode(p remotePaths, published bool) error {
	if published && (p.testing || p.installTesting) {
		return errors.New("Test mode is not available in a published Linux build")
	}
	return nil
}

func newPaths() (remotePaths, error) {
	home, err := homeDirectory()
	if err != nil {
		return remotePaths{}, err
	}
	p := remotePaths{testing: os.Getenv("AGENT_REMOTE_TEST_MODE") == "1", installTesting: os.Getenv("AGENT_QUEUE_INSTALL_TEST_MODE") == "1", home: home}
	if err := refuseTestMode(p, buildinfo.Published()); err != nil {
		return remotePaths{}, err
	}
	stateDirectory, err := defaultStateDirectory(home)
	if err != nil && !p.testing {
		return remotePaths{}, err
	}
	configDirectory, err := defaultConfigDirectory(home)
	if err != nil && !p.testing {
		return remotePaths{}, err
	}
	// Test mode names its own directories and needs no record.
	p.state = filepath.Join(stateDirectory, "remote")
	p.config = filepath.Join(configDirectory, "remote.json")
	p.plist = filepath.Join(home, "Library/LaunchAgents", label+".plist")
	if p.testing {
		if value := os.Getenv("AGENT_REMOTE_STATE"); value != "" {
			p.state = value
		}
		p.config = filepath.Join(p.state, "config.json")
		if value := os.Getenv("AGENT_REMOTE_CONFIG"); value != "" {
			p.config = value
		}
		p.plist = filepath.Join(p.state, label+".plist")
	}
	for _, name := range []string{p.state, p.config, p.plist} {
		if !filepath.IsAbs(name) {
			return remotePaths{}, errors.New("Remote paths must be absolute")
		}
	}
	p.socket = filepath.Join(p.state, "api.sock")
	p.pid = filepath.Join(p.state, "processes.json")
	p.gatewayConfig = filepath.Join(p.state, "gateway.json")
	p.certificate = filepath.Join(p.state, "caddy/pki/authorities/local/root.crt")
	p.log = filepath.Join(p.state, "service.log")
	p.errorFile = filepath.Join(p.state, "error.json")
	p.firewallFile = filepath.Join(p.state, "firewall.json")
	p.children = filepath.Join(p.state, "children")
	if !p.testing {
		if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
			// The app owns the service. These installs have no managed app to complete and no installation record to read (the record
			// is the Mac's, and Windows has no reader for it), so whatever file lies in the data directory is not consulted.
			p.appOwned = true
			return p, nil
		}
		installed, err := appservices.Load(home)
		if err != nil {
			return remotePaths{}, fmt.Errorf("Cannot read managed phone service ownership: %w", err)
		}
		if installed != nil {
			p.managedApp = installed.App
		}
		executable, err := os.Executable()
		if err != nil {
			return remotePaths{}, err
		}
		p.managedCandidate, _ = appservices.BundleForExecutable(executable)
	}
	return p, nil
}

func (p remotePaths) prepare() error {
	for _, directory := range []string{p.state, filepath.Dir(p.config), filepath.Join(p.state, "caddy"), p.children} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
		info, err := lstat(directory)
		if err != nil {
			return err
		}
		if !info.IsDir() || !ownedByCurrentUser(info) {
			return errors.New("Remote access requires private directories owned by the current user")
		}
		if err := protectDirectory(directory); err != nil {
			return err
		}
	}
	return nil
}

func writePrivate(path string, value any) error {
	var data []byte
	var err error
	switch v := value.(type) {
	case []byte:
		data = v
	default:
		data, err = json.Marshal(value)
	}
	if err != nil {
		return err
	}
	f, err := createTemporary(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceFile(name, path)
}

func readPrivate(path string, target any) error { return readPrivateJSON(path, target, true) }

// readPrivateLenient ignores keys it does not know. The record a service writes is read by every
// build, including an older one that must still find and stop a newer writer's service.
func readPrivateLenient(path string, target any) error { return readPrivateJSON(path, target, false) }

func readPrivateJSON(path string, target any, strict bool) error {
	data, err := readPrivateFile(path, 1<<20)
	switch {
	case errors.Is(err, paths.ErrUnsafe):
		return errors.New("Unsafe remote settings ownership or permissions")
	case errors.Is(err, paths.ErrTooLarge):
		return errors.New("Remote settings are too large")
	case err != nil:
		return err
	}
	if _, err := decodeObject(data); err != nil {
		return errors.New("Invalid remote settings")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if strict {
		decoder.DisallowUnknownFields()
	}
	return decoder.Decode(target)
}

var bcryptHash = regexp.MustCompile(`^\$2[aby]\$14\$[./A-Za-z0-9]{53}$`)
var hostPattern = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
var localHostPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
var tokenPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func loadSettings(p remotePaths) (*Settings, error) {
	var raw map[string]json.RawMessage
	if err := readPrivate(p.config, &raw); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if !keysAre(raw, "enabled", "username", "port", "hosts", "password_hash", "secret_key") && !keysAre(raw, "enabled", "username", "port", "hosts", "password_hash", "secret_key", "auth_admission") {
		return nil, errors.New("Invalid remote settings fields")
	}
	for _, name := range []string{"enabled", "username", "port", "hosts", "password_hash", "secret_key"} {
		if bytes.Equal(raw[name], []byte("null")) {
			return nil, errors.New("Invalid remote settings")
		}
	}
	admission, err := parseAuthAdmission(raw["auth_admission"])
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(raw)
	var settings Settings
	if json.Unmarshal(data, &settings) != nil || settings.Username != username || settings.Port < 1024 || settings.Port > 65535 {
		return nil, errors.New("Invalid remote settings")
	}
	if !bcryptHash.MatchString(settings.PasswordHash) || len(settings.SecretKey) < 32 {
		return nil, errors.New("Invalid remote credential configuration")
	}
	if len(settings.Hosts) == 0 {
		return nil, errors.New("Invalid remote host configuration")
	}
	for _, host := range settings.Hosts {
		if !hostPattern.MatchString(host) {
			return nil, errors.New("Invalid remote host configuration")
		}
	}
	settings.AuthAdmission = admission
	return &settings, nil
}

type processRecord struct {
	PID   int    `json:"pid"`
	Birth string `json:"birth"`
}
type generationRecord struct {
	Token      string        `json:"token"`
	Active     bool          `json:"active"`
	Ready      bool          `json:"ready"`
	BootUUID   string        `json:"boot_uuid"`
	Revision   string        `json:"revision"`
	Supervisor processRecord `json:"supervisor"`
	Gateway    string        `json:"gateway,omitempty"`
	// Build is the serve process's embedded build, which the CLI probe compares with its own.
	Build int `json:"build,omitempty"`
}
type childRecord struct {
	PID        int    `json:"pid"`
	Birth      string `json:"birth"`
	Generation string `json:"generation"`
	Role       string `json:"role"`
	BootUUID   string `json:"boot_uuid"`
	Ack        bool   `json:"ack"`
	Ready      bool   `json:"ready,omitempty"`
}

type controller struct {
	p                remotePaths
	ctx              context.Context
	birthFn          func(int) (string, error)
	bootFn           func() (string, error)
	groupFn          func(pid int, birth string) (int, error)
	killFn           func(pid int, birth string, signal syscall.Signal) error
	killGroupFn      func(pid int, birth string, signal syscall.Signal) error
	serviceFn        func(string) error
	reconcileFn      func(string) error
	managedCommand   func([]string) ([]byte, error)
	newCommand       func(context.Context, string, ...string) *exec.Cmd
	installMigration bool
	firewall         firewallControl
	firewallProbe    func(*Settings) firewallFacts // what the host firewall is; tests replace it
	release          context.CancelFunc            // ends a deadline extended for a prompt
	lanCategory      networkCategory
	now              func() time.Time // nil is the clock; tests set it
}

func newController(p remotePaths, ctx context.Context) *controller {
	c := &controller{p: p, ctx: ctx, groupFn: processGroupOf, killFn: signalProcess, killGroupFn: signalProcessGroup}
	c.birthFn = c.processBirth
	c.bootFn = c.bootIdentity
	c.serviceFn = c.serviceAction
	c.reconcileFn = c.reconcileChildren
	c.firewall = platformFirewall(ctx, p)
	c.firewallProbe = c.hostFirewallFacts
	return c
}

func controlEnvironment(testing bool) ([]string, error) {
	home, err := homeDirectory()
	if err != nil {
		return nil, err
	}
	path := toolPath
	if testing {
		path = fixtureToolPath
	}
	env := []string{"HOME=" + home, "PATH=" + path, "GOMAXPROCS=2"}
	platform, err := platformEnvironment()
	if err != nil {
		return nil, err
	}
	for name, value := range platform {
		if name != "HOME" {
			env = append(env, name+"="+value)
		}
	}
	if testing {
		for _, name := range []string{"AGENT_REMOTE_TEST_MODE", "AGENT_REMOTE_STATE", "AGENT_REMOTE_CONFIG", "AGENT_REMOTE_BIND", "AGENT_REMOTE_TEST_CONTROLLER", "AGENT_REMOTE_TEST_HELPER", "AGENT_REMOTE_TEST_ACK_GATE", "AGENT_REMOTE_TEST_CONTROL_ATTEMPT"} {
			if value, ok := os.LookupEnv(name); ok {
				env = append(env, name+"="+value)
			}
		}
	}
	return env, nil
}

func (c *controller) command(arguments []string, input []byte, timeout time.Duration, check bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	newCommand := c.newCommand
	if newCommand == nil {
		newCommand = trustedexec.CommandContext
	}
	cmd := newCommand(ctx, arguments[0], arguments[1:]...)
	cmd.WaitDelay = time.Second
	// Its own group, so a group SIGINT to this process cannot kill a ps or sysctl identity probe.
	ownProcessGroup(cmd)
	environment, err := controlEnvironment(false)
	if err != nil {
		return nil, err
	}
	cmd.Env = environment
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	output := &boundedBuffer{limit: 1 << 20}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, errors.New("A required remote-access tool is unavailable or exceeded its deadline")
	}
	if err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			if errors.Is(err, trustedexec.ErrRefused) {
				return nil, fmt.Errorf("A required remote-access tool is unavailable: %w", err)
			}
			return nil, errors.New("A required remote-access tool is unavailable")
		}
		if check {
			return nil, errors.New("Remote-access tool failed; inspect the private service log")
		}
	}
	return output.Bytes(), nil
}

func (c *controller) lanAddress() (string, error) {
	if c.p.testing && os.Getenv("AGENT_REMOTE_BIND") != "" {
		ip := net.ParseIP(os.Getenv("AGENT_REMOTE_BIND"))
		if ip == nil || ip.To4() == nil {
			return "", errors.New("Invalid test bind address")
		}
		return ip.String(), nil
	}
	if runtime.GOOS != "darwin" {
		ip, category, err := systemLAN(c.ctx)
		c.lanCategory = category
		return ip, err
	}
	interfaces := []string{}
	route, err := c.command([]string{"/sbin/route", "-n", "get", "default"}, nil, 5*time.Second, false)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(route))
	for i, field := range fields {
		if field == "interface:" && i+1 < len(fields) {
			interfaces = append(interfaces, fields[i+1])
			break
		}
	}
	output, err := c.command([]string{"/sbin/ifconfig", "-l"}, nil, 5*time.Second, true)
	if err != nil {
		return "", err
	}
	interfaces = append(interfaces, strings.Fields(string(output))...)
	seen := map[string]bool{}
	for _, name := range interfaces {
		if seen[name] {
			continue
		}
		seen[name] = true
		output, err := c.command([]string{"/usr/sbin/ipconfig", "getifaddr", name}, nil, 5*time.Second, false)
		if err != nil {
			return "", err
		}
		ip := net.ParseIP(strings.TrimSpace(string(output)))
		if privateLAN(ip) {
			return ip.String(), nil
		}
	}
	return "", errors.New("No private LAN IPv4 address is available")
}

func (c *controller) allowedHosts() ([]string, error) {
	ip, err := c.lanAddress()
	if err != nil {
		return nil, err
	}
	hosts := []string{ip}
	if !c.p.testing {
		value := systemHostName()
		if runtime.GOOS == "darwin" {
			name, err := c.command([]string{"/usr/sbin/scutil", "--get", "LocalHostName"}, nil, 5*time.Second, false)
			if err != nil {
				return nil, err
			}
			value = strings.TrimSpace(string(name))
		}
		if localHostPattern.MatchString(value) {
			hosts = append(hosts, strings.ToLower(value)+".local")
		}
	}
	return hosts, nil
}

// darwinMaxPID is the largest PID macOS ps accepts; the kernel assigns less.
const darwinMaxPID = 99999

func (c *controller) processBirth(pid int) (string, error) {
	if pid <= 1 {
		return "", nil
	}
	return c.platformBirth(pid)
}

// psBirth reads one process's birth from ps's text, for platforms without /proc.
func (c *controller) psBirth(pid int) (string, error) {
	// macOS ps refuses the whole command for a PID it could never assign, so a
	// corrupt record must read as exited rather than as a failed listing.
	if runtime.GOOS == "darwin" && pid > darwinMaxPID {
		return "", nil
	}
	// Listing the observer as well tells a process that exited apart from a
	// listing that failed: with it listed, ps exits 0 whether or not pid exists,
	// so a nonzero exit is always a failed listing.
	observer := census.Self()
	output, err := c.command([]string{"/bin/ps", "-p", strconv.Itoa(pid) + "," + strconv.Itoa(observer.PID), "-o", census.Columns}, nil, 5*time.Second, true)
	if err != nil {
		return "", err
	}
	table, err := census.Parse(string(output), observer)
	if err != nil {
		return "", errors.New("Could not establish process identity")
	}
	process, present := table[pid]
	if !present || census.IsZombie(process.State) {
		return "", nil
	}
	// Keep ps's internal spacing: retained process records compare it byte for byte.
	return process.RawBirth, nil
}

func linuxBootIdentity(read func() (string, error)) (string, error) {
	id, err := read()
	if errors.Is(err, census.ErrInvalidBootID) {
		return "", errors.New("Could not establish boot identity")
	}
	return id, err
}

func (c *controller) bootIdentity() (string, error) { return c.platformBoot() }

func (c *controller) record(pid int) (processRecord, error) {
	birth, err := c.birthFn(pid)
	if err != nil {
		return processRecord{}, err
	}
	if birth == "" {
		return processRecord{}, errors.New("Could not establish service process identity")
	}
	return processRecord{PID: pid, Birth: birth}, nil
}

func revision(settings *Settings) string {
	data, _ := json.Marshal(settings)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c *controller) lock(name string, nonblocking bool) (func(), error) {
	name = filepath.Join(c.p.state, name)
	f, err := openPrivate(name, openLock)
	if err != nil {
		return nil, err
	}
	info, err := fstat(f)
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("Unsafe remote coordination lock")
	}
	deadline := time.Now().Add(appservices.RemoteLockWait)
	if c.p.testing && filepath.Base(name) == "control.lock" && os.Getenv("AGENT_REMOTE_TEST_CONTROL_ATTEMPT") == "1" {
		if err := writePrivate(filepath.Join(c.p.state, "control-attempt.json"), map[string]any{"pid": os.Getpid()}); err != nil {
			f.Close()
			return nil, err
		}
	}
	for {
		unlock, busy, err := tryLock(f)
		if err == nil {
			return func() { unlock(); _ = f.Close() }, nil
		}
		if !busy {
			f.Close()
			return nil, err
		}
		if nonblocking || time.Now().After(deadline) || c.ctx.Err() != nil {
			f.Close()
			return nil, errors.New("Remote service registry is busy")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *controller) generation() (*generationRecord, error) {
	var record generationRecord
	if err := readPrivateLenient(c.p.pid, &record); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &record, nil
}

func (p remotePaths) childPath(token, role string) (string, error) {
	if !tokenPattern.MatchString(token) || role != "api" && role != "caddy" {
		return "", errors.New("Invalid service child identity")
	}
	return filepath.Join(p.children, token+"-"+role+".json"), nil
}

func (c *controller) isRunning() bool {
	record, err := c.generation()
	if err != nil || record == nil || !record.Active || !record.Ready || record.Gateway != embeddedGateway {
		return false
	}
	settings, err := loadSettings(c.p)
	if err != nil || settings == nil || !settings.Enabled || record.Revision != revision(settings) {
		return false
	}
	boot, err := c.bootFn()
	if err != nil || boot != record.BootUUID {
		return false
	}
	started, err := c.birthFn(record.Supervisor.PID)
	if err != nil || record.Supervisor.Birth == "" || started != record.Supervisor.Birth {
		return false
	}
	for _, role := range []string{"api"} {
		path, err := c.p.childPath(record.Token, role)
		if err != nil {
			return false
		}
		var child childRecord
		if readPrivate(path, &child) != nil || !child.Ack || !child.Ready || child.Birth == "" || child.Generation != record.Token || child.Role != role || child.BootUUID != boot {
			return false
		}
		birth, err := c.birthFn(child.PID)
		if err != nil || birth != child.Birth {
			return false
		}
	}
	return true
}

func (c *controller) status() (map[string]any, error) {
	settings, err := loadSettings(c.p)
	if err != nil {
		return nil, err
	}
	enabled := settings != nil && settings.Enabled
	running := c.isRunning()
	var failure map[string]any
	err = readPrivate(c.p.errorFile, &failure)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var errorValue any = nil
	if failure != nil {
		errorValue = failure["error"]
	}
	if !enabled && c.unresolvedChildren() && errorValue == nil {
		errorValue = "Remote access is disabled, but owned service cleanup is incomplete"
	} else if enabled && !running && errorValue == nil {
		errorValue = remoteNotRunning
	}
	url, port, cert := "", defaultPort, ""
	if settings != nil {
		url = fmt.Sprintf("https://%s:%d/", settings.Hosts[0], settings.Port)
		port = settings.Port
	}
	if info, err := os.Stat(c.p.certificate); err == nil && info.Mode().IsRegular() {
		cert = c.p.certificate
	}
	admission := defaultAuthAdmission()
	if settings != nil && settings.AuthAdmission != nil {
		admission = *settings.AuthAdmission
	}
	var firewall *firewallAdvice
	if enabled && c.firewall == nil {
		firewall = c.storedFirewallAdvice(settings)
	}
	document := statusDocument(admission, enabled, settings != nil, running, url, port, cert, errorValue, firewall)
	if c.firewall != nil {
		// Where Go manages the firewall's rule (Windows) the status says what it was found to be, which a read of it does not run again.
		document = withFirewallRule(document, c.storedRule(settings))
	}
	return document, nil
}

// statusDocument is `agent-remote status --json`: the one place its shape is written, so a golden test pins what the shells read.
// `firewall` is the host firewall's advice on Linux, where Go only says what the owner of that firewall can do; null elsewhere.
func statusDocument(admission AuthAdmissionSettings, enabled, configured, running bool, url string, port int, certificate string, failure any, firewall *firewallAdvice) map[string]any {
	return map[string]any{"authAdmission": admission, "enabled": enabled, "configured": configured, "running": running, "url": url, "port": port, "username": username, "certificatePath": certificate, "error": failure, "firewall": firewall}
}

const remoteNotRunning = "Remote service is not running"

const managedEnableNotice = "Phone access is turned on. It starts when Agent Queue is running; the app watches these settings and starts it."

// A managed install's enable only records the choice, because the menu bar app
// starts the service. Say so in place of reporting a failure, so a terminal user
// is not left thinking the command did nothing. Only the text of the existing
// "error" field changes; the JSON shape does not.
func (c *controller) explainManagedEnable(status map[string]any) {
	if c.p.appStartsService() && status["running"] == false && status["error"] == remoteNotRunning {
		status["error"] = managedEnableNotice
	}
}

func readConfigurationInput(reader io.Reader) (map[string]json.RawMessage, error) {
	type result struct {
		data []byte
		err  error
	}
	ready := make(chan result, 1)
	go func() { data, err := io.ReadAll(io.LimitReader(reader, 4097)); ready <- result{data, err} }()
	select {
	case value := <-ready:
		if value.err != nil {
			return nil, errors.New("Configure expects JSON on stdin")
		}
		if len(value.data) > 4096 {
			return nil, errors.New("Configure input is too large")
		}
		fields, err := decodeObject(value.data)
		if err != nil {
			return nil, errors.New("Configure expects JSON on stdin")
		}
		if !keysAre(fields, "password") && !keysAre(fields, "password", "port") && !keysAre(fields, "password", "auth_admission") && !keysAre(fields, "password", "port", "auth_admission") {
			return nil, errors.New("Configure accepts only password, optional port and auth_admission")
		}
		return fields, nil
	case <-time.After(5 * time.Second):
		return nil, errors.New("Configure stdin did not finish before its deadline")
	}
}

type preparedConfiguration struct {
	passwordHash  string
	port          int
	authAdmission *AuthAdmissionSettings
}

func prepareConfiguration(value map[string]json.RawMessage) (*preparedConfiguration, error) {
	password, ok := text(value["password"])
	if !ok || utf8.RuneCountInString(password) < 4 || !printable(password) {
		return nil, passwordRefusal("Use at least 4 characters. No special characters required.")
	}
	if len(password) > 72 {
		return nil, passwordRefusal("Password must be at most 72 UTF-8 bytes for bcrypt")
	}
	port := int64(defaultPort)
	if value["port"] != nil {
		var valid bool
		port, valid = integer(value["port"], 1024, 65535)
		if !valid {
			return nil, errors.New("Port must be from 1024 to 65535")
		}
	}
	admission, err := parseAuthAdmission(value["auth_admission"])
	if err != nil {
		return nil, err
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), 14)
	if err != nil {
		return nil, err
	}
	hash := strings.TrimSpace(string(hashed))
	if !bcryptHash.MatchString(hash) {
		return nil, errors.New("Could not generate a valid password hash")
	}
	return &preparedConfiguration{passwordHash: hash, port: int(port), authAdmission: admission}, nil
}

func (c *controller) applyConfiguration(prepared *preparedConfiguration) error {
	if err := c.p.prepare(); err != nil {
		return err
	}
	// Read the latest enabled choice under control.lock, after expensive hashing.
	previous, err := loadSettings(c.p)
	if err != nil {
		return err
	}
	hosts, err := c.allowedHosts()
	if err != nil {
		return err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	settings := &Settings{Enabled: previous != nil && previous.Enabled, Username: username, Port: prepared.port, Hosts: hosts, PasswordHash: prepared.passwordHash, SecretKey: hex.EncodeToString(key)}
	settings.AuthAdmission = prepared.authAdmission
	if settings.AuthAdmission == nil && previous != nil {
		settings.AuthAdmission = previous.AuthAdmission
	}
	// Validate only. Keep configure pure with respect to gateway state; only the
	// acknowledged service child may create certificate material or bind ports.
	if _, err := newGateway(settings, nil); err != nil {
		return err
	}
	if err := writePrivate(c.p.config, settings); err != nil {
		return err
	}
	if settings.Enabled {
		return c.enable()
	}
	if _, err := os.Lstat(c.p.errorFile); err == nil || c.unresolvedChildren() {
		if err := c.stopOwnedService(); err != nil {
			return err
		}
		return removeIfExists(c.p.errorFile)
	}
	return nil
}

func xmlText(value string) string {
	var buffer bytes.Buffer
	_ = xml.EscapeText(&buffer, []byte(value))
	return buffer.String()
}
func (c *controller) launchAgent() error {
	if c.p.appStartsService() {
		return nil // The app owns the service: it supervises it as its child.
	}
	if c.p.managedCandidate != "" {
		return errors.New("Complete Agent Queue installation before enabling phone access")
	}
	if err := os.MkdirAll(filepath.Dir(c.p.plist), 0700); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	var environment strings.Builder
	entries, err := controlEnvironment(false)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		parts := strings.SplitN(entry, "=", 2)
		environment.WriteString("<key>" + xmlText(parts[0]) + "</key><string>" + xmlText(parts[1]) + "</string>")
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n" +
		`<plist version="1.0"><dict><key>Label</key><string>` + label + `</string><key>ProgramArguments</key><array><string>` + xmlText(executable) + `</string><string>serve</string></array><key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict><key>ThrottleInterval</key><integer>10</integer><key>ProcessType</key><string>Background</string><key>Umask</key><integer>63</integer><key>EnvironmentVariables</key><dict>` + environment.String() + `</dict><key>StandardOutPath</key><string>` + xmlText(c.p.log) + `</string><key>StandardErrorPath</key><string>` + xmlText(c.p.log) + `</string></dict></plist>`
	return writePrivate(c.p.plist, []byte(plist))
}

func (c *controller) serviceAction(action string) error {
	// The installer strips AGENT_REMOTE_* from the helper it runs, so its test
	// mode arrives alone. Neither a private HOME nor a test PATH isolates
	// Service Management or /bin/launchctl.
	if c.p.installTesting {
		return errors.New("Installer test mode cannot control phone access services")
	}
	if c.p.appOwned {
		// The app starts `agent-remote serve` after this command returns, and stopOwnedService ends it by its recorded process.
		return nil
	}
	if c.p.managedApp != "" {
		return c.managedServiceAction(action)
	}
	if c.p.testing {
		if action != "stop" {
			return nil
		}
		record, err := c.generation()
		if err != nil || record == nil {
			return err
		}
		boot, err := c.bootFn()
		if err != nil {
			return err
		}
		if record.BootUUID != boot || record.Supervisor.PID == os.Getpid() || record.Supervisor.Birth == "" {
			return nil
		}
		birth, err := c.birthFn(record.Supervisor.PID)
		if err != nil {
			return err
		}
		// This is the test-only stand-in for the service manager; it sends SIGTERM everywhere. Where that ends the supervisor at
		// once, only a test that does not look at the supervisor's cleanup uses it.
		if birth == record.Supervisor.Birth {
			err := c.killFn(record.Supervisor.PID, record.Supervisor.Birth, syscall.SIGTERM)
			if err != syscall.ESRCH {
				return err
			}
		}
		return nil
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if action == "stop" {
		_, err := c.command([]string{"/bin/launchctl", "bootout", domain + "/" + label}, nil, 5*time.Second, false)
		return err
	}
	_, err := c.command([]string{"/bin/launchctl", "bootstrap", domain, c.p.plist}, nil, 5*time.Second, true)
	return err
}

// A managed install returns at once: the menu bar app starts the service after
// this command exits, so there is nothing to wait for. An unmanaged install
// starts its own LaunchAgent and confirms that it became ready.
func (c *controller) waitsForServiceStart() bool {
	return !c.p.testing && !c.p.appStartsService()
}

func (c *controller) enable() error {
	if c.p.managedCandidate != "" && c.p.managedApp == "" {
		return errors.New("Complete Agent Queue installation before enabling phone access")
	}
	if c.p.managedApp != "" {
		if !c.installMigration {
			data, err := defaultDataDirectory(c.p.home)
			if err != nil {
				return fmt.Errorf("Cannot verify completed installation before enabling phone access: %w", err)
			}
			pending := filepath.Join(data, "install-in-progress.json")
			if _, err := appservices.ReadFile(c.p.home, pending, 16384, false); err == nil {
				return errors.New("Installation is incomplete; finish the installer before enabling phone access")
			} else if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("Cannot verify completed installation before enabling phone access: %w", err)
			}
		}
	}
	if err := c.p.prepare(); err != nil {
		return err
	}
	settings, err := loadSettings(c.p)
	if err != nil {
		return err
	}
	if settings == nil {
		return errors.New("Configure a password before enabling remote access")
	}
	hosts, err := c.allowedHosts()
	if err != nil {
		return err
	}
	// Before phone access is recorded as on: a declined prompt leaves it off. An update's
	// migration never asks for administrator rights.
	if c.firewall != nil {
		program, err := os.Executable()
		if err != nil {
			return err
		}
		if err := c.firewallStep(func() error { return c.firewall.ensure(program, settings.Port, !c.installMigration) }); err != nil {
			c.recordFailedEnsure(settings.Port, err)
			return c.firewallFailure(settings, err)
		}
		// ensure verified the rule after writing it, so what is kept is what was seen.
		c.recordRule(settings.Port, ruleAllowed)
	}
	settings.Enabled = true
	settings.Hosts = hosts
	if err := writePrivate(c.p.config, settings); err != nil {
		return err
	}
	if err := c.stopOwnedService(); err != nil {
		return err
	}
	if err := c.launchAgent(); err != nil {
		return err
	}
	if err := c.serviceFn("start"); err != nil {
		return err
	}
	if c.waitsForServiceStart() {
		deadline := time.Now().Add(15 * time.Second)
		for !c.isRunning() && time.Now().Before(deadline) && c.ctx.Err() == nil {
			time.Sleep(150 * time.Millisecond)
		}
		if !c.isRunning() {
			return errors.New("Remote access was enabled but its service did not become ready")
		}
	}
	if c.firewall == nil {
		if advice := c.recordFirewallAdvice(settings); advice != nil && !c.p.testing {
			fmt.Fprintln(os.Stderr, advice.text())
		}
	}
	// Phone access is on, but the firewall rule does not cover this network.
	switch c.lanCategory {
	case categoryPublic:
		return writePrivate(c.p.errorFile, map[string]any{"error": publicNetworkNotice})
	case categoryDomain:
		return writePrivate(c.p.errorFile, map[string]any{"error": domainNetworkNotice})
	}
	return removeIfExists(c.p.errorFile)
}

// firewallFailure leaves phone access off whatever configure or an earlier enable recorded, so
// it never reads as on while its port is not allowed. An update has no one to tell and must not
// fail, so it records the reason as the phone-access error and succeeds.
func (c *controller) firewallFailure(settings *Settings, cause error) error {
	settings.Enabled = false
	if err := writePrivate(c.p.config, settings); err != nil {
		return errors.Join(cause, err)
	}
	if err := c.stopOwnedService(); err != nil {
		return errors.Join(cause, err)
	}
	if c.installMigration {
		return writePrivate(c.p.errorFile, map[string]any{"error": cause.Error()})
	}
	return cause
}

// firewallStep runs a firewall change and gives the command back the time it took: the answer to
// an administrator prompt is the user's time, not part of the lifecycle's deadline.
func (c *controller) firewallStep(step func() error) error {
	now := c.now
	if now == nil {
		now = time.Now
	}
	started := now()
	err := step()
	if deadline, ok := c.ctx.Deadline(); ok {
		c.ctx, c.release = context.WithDeadline(context.WithoutCancel(c.ctx), deadline.Add(now().Sub(started)))
	}
	return err
}

func (c *controller) disable() error {
	if err := c.p.prepare(); err != nil {
		return err
	}
	settings, err := loadSettings(c.p)
	if err != nil {
		return err
	}
	if settings != nil {
		settings.Enabled = false
		if err := writePrivate(c.p.config, settings); err != nil {
			return err
		}
	}
	if err := c.stopOwnedService(); err != nil {
		return err
	}
	_ = removeIfExists(c.p.firewallFile)
	if c.firewall != nil {
		if c.installMigration {
			// An update never prompts and never erases a reason an earlier one recorded.
			if err := c.firewall.remove(false); err != nil {
				return c.noteForUpdate(err)
			}
			// The rule is gone, by hand: the reason that it remained is stale.
			var recorded map[string]any
			if readPrivate(c.p.errorFile, &recorded) == nil && recorded["error"] == errFirewallLeftover.Error() {
				return removeIfExists(c.p.errorFile)
			}
			return nil
		}
		if err := c.firewallStep(func() error { return c.firewall.remove(true) }); err != nil {
			return err
		}
	}
	return removeIfExists(c.p.errorFile)
}

// noteForUpdate records why phone access is not as it should be, unless an earlier reason is
// already recorded, and lets the update succeed.
func (c *controller) noteForUpdate(cause error) error {
	if _, err := os.Lstat(c.p.errorFile); err == nil {
		return nil
	}
	return writePrivate(c.p.errorFile, map[string]any{"error": cause.Error()})
}

// migrate is invoked by the installer while Main holds control.lock. Read the
// latest user choice after acquiring that lock; a stale installation snapshot
// must never turn access back on after the user disabled it.
func (c *controller) migrate() error {
	settings, err := loadSettings(c.p)
	if err != nil {
		return err
	}
	if settings != nil && settings.Enabled {
		return c.enable()
	}
	return c.disable()
}

func removeIfExists(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (c *controller) deactivate(token string) error {
	unlock, err := c.lock("registry.lock", false)
	if err != nil {
		return err
	}
	defer unlock()
	record, err := c.generation()
	if err != nil {
		return err
	}
	if record != nil && (token == "" || record.Token == token) {
		record.Active = false
		record.Ready = false
		return writePrivate(c.p.pid, record)
	}
	return nil
}

func (c *controller) childRecords() ([]string, error) {
	return filepath.Glob(filepath.Join(c.p.children, "*.json"))
}
func (c *controller) validateChild(path string, record childRecord) error {
	expected, err := c.p.childPath(record.Generation, record.Role)
	if err != nil || path != expected || record.PID <= 1 || record.Birth == "" || record.BootUUID == "" {
		return errors.New("Unknown service child record; refusing to signal it")
	}
	return nil
}

func (c *controller) reconcileChildren(token string) error {
	boot, err := c.bootFn()
	if err != nil {
		return err
	}
	paths, err := c.childRecords()
	if err != nil {
		return err
	}
	for _, path := range paths {
		var record childRecord
		if err := readPrivate(path, &record); err != nil {
			return err
		}
		if token != "" && record.Generation != token {
			continue
		}
		if err := c.validateChild(path, record); err != nil {
			return err
		}
		birth, err := c.birthFn(record.PID)
		if err != nil {
			return err
		}
		if record.BootUUID == boot && birth == record.Birth {
			for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
				birth, err = c.birthFn(record.PID)
				if err != nil {
					return err
				}
				if birth != record.Birth {
					break
				}
				if record.PID == os.Getpid() {
					return errors.New("Owned service group identity could not be verified")
				}
				group, err := c.groupFn(record.PID, record.Birth)
				if err == syscall.ESRCH {
					break
				}
				if err != nil {
					return err
				}
				if group != record.PID {
					return errors.New("Owned service group identity could not be verified")
				}
				// Recheck after group lookup: a recycled PID must never receive a signal.
				birth, err = c.birthFn(record.PID)
				if err != nil {
					return err
				}
				if birth != record.Birth {
					break
				}
				if err := c.killGroupFn(record.PID, record.Birth, signal); err == syscall.ESRCH {
					break
				} else if err != nil {
					return err
				}
				deadline := time.Now().Add(2 * time.Second)
				for {
					birth, err = c.birthFn(record.PID)
					if err != nil {
						return err
					}
					if birth != record.Birth || time.Now().After(deadline) {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			birth, err = c.birthFn(record.PID)
			if err != nil {
				return err
			}
			if birth == record.Birth {
				return errors.New("An owned remote service process did not stop")
			}
		}
		if err := removeIfExists(path); err != nil {
			return err
		}
	}
	return nil
}

func (c *controller) unresolvedChildren() bool {
	paths, err := c.childRecords()
	if err != nil {
		return true
	}
	if len(paths) == 0 {
		return false
	}
	boot, err := c.bootFn()
	if err != nil {
		return true
	}
	for _, path := range paths {
		var record childRecord
		if readPrivate(path, &record) != nil || c.validateChild(path, record) != nil {
			return true
		}
		birth, err := c.birthFn(record.PID)
		if err != nil {
			return true
		}
		if record.BootUUID == boot && birth == record.Birth {
			return true
		}
	}
	return false
}

func (c *controller) stopSupervisor() error {
	return c.stopSupervisorWithGrace(3 * time.Second)
}

func (c *controller) stopSupervisorWithGrace(grace time.Duration) error {
	record, err := c.generation()
	if err != nil || record == nil {
		return err
	}
	boot, err := c.bootFn()
	if err != nil {
		return err
	}
	if record.BootUUID != boot || record.Supervisor.Birth == "" {
		return nil
	}
	pid := record.Supervisor.PID
	if pid <= 1 {
		return errors.New("Invalid supervisor identity; refusing to signal it")
	}
	birth, err := c.birthFn(pid)
	if err != nil {
		return err
	}
	if birth != record.Supervisor.Birth {
		return nil
	}
	if pid == os.Getpid() {
		return errors.New("Refusing to stop the current control process")
	}
	// Where SIGTERM would end the supervisor at once, the stop has already asked it: the generation was deactivated, which
	// it polls and answers by cleaning up and exiting. Send nothing, and give that the grace before forcing anything.
	if !termEndsAtOnce {
		if err := c.killFn(pid, record.Supervisor.Birth, syscall.SIGTERM); err == syscall.ESRCH {
			return nil
		} else if err != nil {
			return err
		}
	}
	deadline := time.Now().Add(grace)
	for {
		birth, err = c.birthFn(pid)
		if err != nil {
			return err
		}
		if birth != record.Supervisor.Birth {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// A PID can be recycled after the final wait-loop observation. Establish the
	// complete identity again immediately before escalation.
	boot, err = c.bootFn()
	if err != nil {
		return err
	}
	if boot != record.BootUUID {
		return nil
	}
	birth, err = c.birthFn(pid)
	if err != nil {
		return err
	}
	if birth != record.Supervisor.Birth {
		return nil
	}
	if err := c.killFn(pid, record.Supervisor.Birth, syscall.SIGKILL); err != syscall.ESRCH {
		return err
	}
	return nil
}

func (c *controller) stopOwnedService() error {
	var failures []string
	for _, action := range []func() error{func() error { return c.deactivate("") }, func() error { return c.serviceFn("stop") }, c.stopSupervisor} {
		if err := action(); err != nil {
			failures = append(failures, err.Error())
		}
	}
	unlock, err := c.lock("registry.lock", false)
	if err != nil {
		failures = append(failures, err.Error())
	} else {
		err = c.reconcileFn("")
		if err == nil {
			var record *generationRecord
			record, err = c.generation()
			if err == nil && record != nil && !record.Active {
				err = removeIfExists(c.p.pid)
			}
		}
		unlock()
		if err != nil {
			failures = append(failures, err.Error())
		}
	}
	if len(failures) > 0 {
		message := "Remote shutdown reported errors: " + strings.Join(failures, "; ")
		if err := writePrivate(c.p.errorFile, map[string]any{"error": message}); err != nil {
			return fmt.Errorf("%s; failure state could not be saved: %w", message, err)
		}
		return errors.New(message)
	}
	return nil
}

func (c *controller) parentValid(record *generationRecord, settings *Settings, token string) bool {
	if record == nil || settings == nil || record.Token != token || !record.Active || !settings.Enabled || record.Revision != revision(settings) || record.Supervisor.Birth == "" {
		return false
	}
	boot, err := c.bootFn()
	if err != nil || boot != record.BootUUID {
		return false
	}
	birth, err := c.birthFn(record.Supervisor.PID)
	return err == nil && birth == record.Supervisor.Birth
}

func (c *controller) childMain(role, token string) error {
	if role != "api" {
		return errors.New("Legacy gateway children cannot be started")
	}
	path, err := c.p.childPath(token, role)
	if err != nil {
		return err
	}
	own, err := c.record(os.Getpid())
	if err != nil {
		return err
	}
	boot, err := c.bootFn()
	if err != nil {
		return err
	}
	unlock, err := c.lock("registry.lock", false)
	if err != nil {
		return err
	}
	parent, err := c.generation()
	if err != nil {
		unlock()
		return err
	}
	settings, err := loadSettings(c.p)
	if err != nil {
		unlock()
		return err
	}
	if !c.parentValid(parent, settings, token) {
		unlock()
		return nil
	}
	if err := writePrivate(path, childRecord{PID: own.PID, Birth: own.Birth, Generation: token, Role: role, BootUUID: boot}); err != nil {
		unlock()
		return err
	}
	unlock()
	acknowledged := false
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		parent, err := c.generation()
		if err != nil {
			return err
		}
		settings, err := loadSettings(c.p)
		if err != nil {
			return err
		}
		if !c.parentValid(parent, settings, token) {
			return nil
		}
		var record childRecord
		if err := readPrivate(path, &record); err != nil {
			return err
		}
		if record.Ack {
			acknowledged = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !acknowledged {
		return nil
	}
	return c.apiProcess(token)
}

func (c *controller) acknowledgedAPI(token string) (*Settings, error) {
	parent, err := c.generation()
	if err != nil {
		return nil, err
	}
	settings, err := loadSettings(c.p)
	if err != nil {
		return nil, err
	}
	if !c.parentValid(parent, settings, token) || parent.Gateway != embeddedGateway {
		return nil, errors.New("Remote service generation is no longer active")
	}
	path, err := c.p.childPath(token, "api")
	if err != nil {
		return nil, err
	}
	var child childRecord
	if err := readPrivate(path, &child); err != nil {
		return nil, err
	}
	own, err := c.record(os.Getpid())
	if err != nil {
		return nil, err
	}
	if !child.Ack || child.PID != own.PID || child.Birth != own.Birth || child.Generation != token || child.Role != "api" || child.BootUUID != parent.BootUUID {
		return nil, errors.New("Embedded gateway requires an acknowledged owned service process")
	}
	return settings, nil
}

func (c *controller) apiProcess(token string) error {
	settings, err := c.acknowledgedAPI(token)
	if err != nil {
		return err
	}
	ca, err := loadAuthority(c.p, settings.Hosts)
	if err != nil {
		return err
	}
	gatewayLog, err := openGatewayLog(c.p)
	if err != nil {
		return err
	}
	defer gatewayLog.Close()
	ca.errorLog = gatewayLog
	ctx, stop := signal.NotifyContext(c.ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	var runner Runner
	if c.p.testing && os.Getenv("AGENT_REMOTE_TEST_CONTROLLER") != "" {
		executable := os.Getenv("AGENT_REMOTE_TEST_CONTROLLER")
		if !filepath.IsAbs(executable) {
			return errors.New("Test controller must be an absolute executable")
		}
		runner = executableRunner(executable)
	}
	handler, err := NewHandler(*settings, runner, APIOptions{TestMode: c.p.testing})
	if err != nil {
		return err
	}
	chain, err := newGateway(settings, handler)
	if err != nil {
		return err
	}
	if _, err := c.acknowledgedAPI(token); err != nil {
		return err
	}
	// Issue the first leaf now so CA creation or intermediate renewal fails
	// before the listener opens and root.crt exists before readiness checks.
	if _, err := ca.certificate(); err != nil {
		fmt.Fprintf(gatewayLog, "%s certificate authority: %v\n", time.Now().Format(time.RFC3339), err)
		return err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(settings.Hosts[0], strconv.Itoa(settings.Port)))
	if err != nil {
		fmt.Fprintf(gatewayLog, "%s listener: %v\n", time.Now().Format(time.RFC3339), err)
		return errors.New("Embedded HTTPS gateway could not start; inspect the private gateway log")
	}
	server, serverDone := serveGateway(listener, ca, chain, gatewayLog)
	defer func() {
		grace, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = server.Shutdown(grace)
		cancel()
		_ = server.Close()
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !gatewayReady(ctx, c.p, settings) {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case err := <-serverDone:
			return err
		default:
		}
		if time.Now().After(deadline) {
			return errors.New("Embedded HTTPS gateway did not become ready")
		}
		time.Sleep(50 * time.Millisecond)
	}
	unlock, err := c.lock("registry.lock", false)
	if err != nil {
		return err
	}
	if _, err := c.acknowledgedAPI(token); err != nil {
		unlock()
		return err
	}
	path, _ := c.p.childPath(token, "api")
	var child childRecord
	if err := readPrivate(path, &child); err != nil {
		unlock()
		return err
	}
	child.Ready = true
	err = writePrivate(path, child)
	unlock()
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-serverDone:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

type serviceChild struct {
	cmd  *exec.Cmd
	done chan error
}

func (child *serviceChild) departed() bool {
	select {
	case <-child.done:
		return true
	default:
		return false
	}
}

func selfArguments(action ...string) ([]string, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{executable}
	if os.Getenv("AGENT_REMOTE_TEST_MODE") == "1" && os.Getenv("AGENT_REMOTE_TEST_HELPER") == "1" {
		args = append(args, "-test.run=^TestRemoteProcessHelper$", "--")
	}
	return append(args, action...), nil
}

func (c *controller) supervisor() (result error) {
	if err := c.p.prepare(); err != nil {
		return err
	}
	settings, err := loadSettings(c.p)
	if err != nil {
		return err
	}
	if settings == nil || !settings.Enabled {
		return nil
	}
	unlockSupervisor, err := c.lock("supervisor.lock", true)
	if err != nil {
		return errors.New("Remote supervisor is already running")
	}
	defer unlockSupervisor()
	ctx, stop := signal.NotifyContext(c.ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	ctx, stopWatching := lifelineContext(ctx)
	defer stopWatching()
	if err := c.deactivate(""); err != nil {
		return err
	}
	unlock, err := c.lock("registry.lock", false)
	if err != nil {
		return err
	}
	if err := c.reconcileFn(""); err != nil {
		unlock()
		return err
	}
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		unlock()
		return err
	}
	token := hex.EncodeToString(key)
	boot, err := c.bootFn()
	if err != nil {
		unlock()
		return err
	}
	own, err := c.record(os.Getpid())
	if err != nil {
		unlock()
		return err
	}
	if err := writePrivate(c.p.pid, generationRecord{Token: token, Active: true, BootUUID: boot, Revision: revision(settings), Supervisor: own, Gateway: embeddedGateway, Build: serveBuild()}); err != nil {
		unlock()
		return err
	}
	unlock()
	var children []*serviceChild
	defer func() {
		var cleanup []error
		if err := c.deactivate(token); err != nil {
			cleanup = append(cleanup, err)
		}
		unlock, err := c.lock("registry.lock", false)
		if err != nil {
			cleanup = append(cleanup, err)
		} else {
			if err := c.reconcileFn(token); err != nil {
				cleanup = append(cleanup, err)
			} else {
				current, err := c.generation()
				if err != nil {
					cleanup = append(cleanup, err)
				} else if current != nil && current.Token == token {
					if err := removeIfExists(c.p.pid); err != nil {
						cleanup = append(cleanup, err)
					}
				}
			}
			unlock()
		}
		for _, child := range children {
			select {
			case <-child.done:
			case <-time.After(3 * time.Second):
				cleanup = append(cleanup, errors.New("Owned remote child did not exit"))
			}
		}
		if len(cleanup) == 0 {
			if info, err := lstat(c.p.socket); err == nil && info.Mode()&os.ModeSocket != 0 && ownedByCurrentUser(info) {
				_ = os.Remove(c.p.socket)
			}
		}
		result = errors.Join(append([]error{result}, cleanup...)...)
		if result != nil {
			_ = writePrivate(c.p.errorFile, map[string]any{"error": result.Error()})
		}
	}()
	if info, err := lstat(c.p.socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 || !ownedByCurrentUser(info) {
			return errors.New("Refusing to remove an unknown API socket")
		}
		if err := os.Remove(c.p.socket); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := newGateway(settings, nil); err != nil {
		return err
	}
	// Caddy-era gateway.json embedded the password hash; it is no longer written.
	if err := removeIfExists(c.p.gatewayConfig); err != nil {
		return err
	}
	log, err := openPrivate(c.p.log, openAppendLog)
	if err != nil {
		return err
	}
	defer log.Close()
	info, err := fstat(log)
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 {
		return errors.New("Unsafe remote service log")
	}
	spawn := func(role string) (*serviceChild, error) {
		args, err := selfArguments("child", role, token)
		if err != nil {
			return nil, err
		}
		cmd, err := selfexec.Command(args[1:]...)
		if err != nil {
			return nil, err
		}
		if cmd.Env, err = controlEnvironment(c.p.testing); err != nil {
			return nil, err
		}
		cmd.Stderr = log
		cmd.Stdout = log
		release, err := startOwned(cmd)
		if err != nil {
			return nil, err
		}
		child := &serviceChild{cmd: cmd, done: make(chan error)}
		children = append(children, child)
		go func() { _ = cmd.Wait(); release(); close(child.done) }()
		path, err := c.p.childPath(token, role)
		if err != nil {
			return nil, err
		}
		deadline := time.Now().Add(8 * time.Second)
		for {
			_, err := os.Lstat(path)
			if err == nil || child.departed() || time.Now().After(deadline) || ctx.Err() != nil {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		if c.p.testing && role == "api" {
			gate := os.Getenv("AGENT_REMOTE_TEST_ACK_GATE")
			for gate != "" && time.Now().Before(deadline) && ctx.Err() == nil {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		unlock, err := c.lock("registry.lock", false)
		if err != nil {
			return nil, err
		}
		defer unlock()
		var record childRecord
		if err := readPrivate(path, &record); err != nil {
			return nil, errors.New("Service child registration was not acknowledged")
		}
		current, err := c.generation()
		if err != nil {
			return nil, err
		}
		birth, err := c.birthFn(cmd.Process.Pid)
		if err != nil {
			return nil, err
		}
		if current == nil || current.Token != token || !current.Active || record.PID != cmd.Process.Pid || record.Birth == "" || birth != record.Birth || record.BootUUID != boot || record.Generation != token || record.Role != role {
			return nil, errors.New("Service child registration was not acknowledged")
		}
		record.Ack = true
		if err := writePrivate(path, record); err != nil {
			return nil, err
		}
		return child, nil
	}
	api, err := spawn("api")
	if err != nil {
		return err
	}
	deadline := time.Now().Add(18 * time.Second)
	ready := false
	for time.Now().Before(deadline) && !api.departed() && ctx.Err() == nil {
		path, _ := c.p.childPath(token, "api")
		var registered childRecord
		if readPrivate(path, &registered) == nil && registered.Ready && gatewayReady(ctx, c.p, settings) {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		return errors.New("HTTPS gateway did not start")
	}
	unlock, err = c.lock("registry.lock", false)
	if err != nil {
		return err
	}
	current, err := c.generation()
	if err != nil {
		unlock()
		return err
	}
	if current == nil || current.Token != token || !current.Active {
		unlock()
		return errors.New("Service generation was superseded during startup")
	}
	current.Ready = true
	err = writePrivate(c.p.pid, current)
	unlock()
	if err != nil {
		return err
	}
	if err := removeIfExists(c.p.errorFile); err != nil {
		return err
	}
	for ctx.Err() == nil {
		current, err := c.generation()
		if err != nil {
			return err
		}
		if current == nil || current.Token != token || !current.Active {
			break
		}
		if slices.ContainsFunc(children, func(child *serviceChild) bool { return child.departed() }) {
			return errors.New("A remote service child exited unexpectedly")
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

// lifelineContext ends ctx when the lifeline closes, which is when the app that supervises this process is gone. On Unix a
// closed lifeline already sends the process SIGTERM, which the caller's signal context handles, so this adds nothing there.
// On Windows nothing sends a signal, and a process that has not asked to be told is ended outright (see internal/lifeline),
// so without this the supervisor's cleanup (deactivating its generation, ending its children, removing its records) would
// be skipped on every stop by the app.
func lifelineContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	closed := make(chan os.Signal, 1)
	lifeline.Notify(closed)
	go func() {
		select {
		case <-closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// Main is the standalone remote controller entrypoint.
func Main(arguments []string) int {
	// What a launcher compares with its own build before it starts `serve` (ADR 0014, decision 8): the
	// number linked into this file, never one read from disk. It needs nothing else, so it runs first.
	if len(arguments) == 2 && arguments[0] == "version" && arguments[1] == "--build" {
		fmt.Println(buildinfo.Number())
		return 0
	}
	// First, before anything can spawn a process: see internal/lifeline.
	lifeline.Adopt(len(arguments) > 0 && arguments[0] == "serve")
	return runMain(arguments, os.Stdin, prepareConfiguration, defaultLifecycleContext)
}

func defaultLifecycleContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), appservices.ControllerLifecycleTimeout)
}

func runMain(arguments []string, inputReader io.Reader, prepare func(map[string]json.RawMessage) (*preparedConfiguration, error), lifecycleContext func() (context.Context, context.CancelFunc)) int {
	arguments, marker, marked, markerErr := backend.TakeReexecMarker(arguments)
	if markerErr != nil {
		return printFailure(markerErr)
	}
	reexecArguments := arguments
	if len(arguments) == 1 && (arguments[0] == "--help" || arguments[0] == "-h") {
		fmt.Println(remoteUsage)
		return 0
	}
	if len(arguments) == 2 && (arguments[1] == "--help" || arguments[1] == "-h") {
		switch arguments[0] {
		case "status", "configure", "enable", "disable", "serve":
			fmt.Println(remoteUsage)
			return 0
		}
	}
	defer privateUmask()()
	if len(arguments) == 0 {
		return printFailure(errors.New(remoteUsage))
	}
	action := arguments[0]
	valid := false
	switch action {
	case "status":
		valid = statusArguments(arguments[1:])
	case "configure", "enable", "disable", "migrate", "serve":
		valid = len(arguments) == 1
	case "child":
		valid = len(arguments) == 3 && arguments[1] == "api" && tokenPattern.MatchString(arguments[2])
	}
	if !valid {
		return printFailure(errors.New("Invalid remote controller arguments"))
	}
	p, err := newPaths()
	if err != nil {
		return printFailure(err)
	}
	// Every action but status changes settings, services or processes. Refuse
	// before the first write: the failure state file is one of them.
	if p.installTesting && action != "status" {
		return printFailure(errors.New("Installer test mode cannot change phone access"))
	}
	if err = newController(p, context.Background()).probeService(action, buildinfo.Number(), marked, marker, reexecArguments); err != nil {
		return printFailure(err)
	}
	var prepared *preparedConfiguration
	var preparationErr error
	if action == "configure" {
		var input map[string]json.RawMessage
		input, preparationErr = readConfigurationInput(inputReader)
		if preparationErr == nil {
			prepared, preparationErr = prepare(input)
		}
	}
	// Credential preparation has no service side effects and must not consume
	// the finite stop/start budget, especially on slower CPUs. Only lifecycle
	// work holds control.lock; applyConfiguration rereads authoritative settings.
	ctx := context.Background()
	var cancel context.CancelFunc
	if action == "configure" || action == "enable" || action == "disable" || action == "migrate" {
		ctx, cancel = lifecycleContext()
		defer cancel()
	}
	c := newController(p, ctx)
	defer func() {
		if c.release != nil {
			c.release()
		}
	}()
	c.installMigration = action == "migrate"
	switch action {
	case "configure", "enable", "disable", "migrate":
		if err = p.prepare(); err != nil {
			return printFailure(err)
		}
		unlock, lockErr := c.lock("control.lock", false)
		if lockErr != nil {
			return printFailure(lockErr)
		}
		defer unlock()
		switch action {
		case "configure":
			err = preparationErr
			if err == nil {
				err = c.applyConfiguration(prepared)
			}
		case "enable":
			err = c.enable()
		case "disable":
			err = c.disable()
		case "migrate":
			err = c.migrate()
		}
		if err != nil {
			if saveErr := writePrivate(p.errorFile, map[string]any{"error": err.Error()}); saveErr != nil {
				return printFailure(errors.New("Remote control failed and its failure state could not be saved"))
			}
			return printFailure(err)
		}
	case "serve":
		err = c.supervisor()
		if err != nil {
			return printFailure(err)
		}
		return 0
	case "child":
		err = c.childMain(arguments[1], arguments[2])
		if err != nil {
			return printFailure(err)
		}
		return 0
	}
	if action == "status" && slices.Contains(arguments, "--check-firewall") {
		c.checkFirewall()
	}
	status, err := c.status()
	if err != nil {
		return printFailure(err)
	}
	if action == "enable" {
		c.explainManagedEnable(status)
	}
	_ = json.NewEncoder(os.Stdout).Encode(status)
	return 0
}

// passwordRefusal is Go's refusal of the password itself. It alone is printed with `"kind": "password"`, so a shell marks the
// password field for it and for nothing else (a lock, a failed enable and a bad port are not about the password).
type passwordRefusal string

func (e passwordRefusal) Error() string { return string(e) }

// failureDocument is what a failed command prints: its sentence, and the kind only where a shell must know which field it is about.
func failureDocument(err error) map[string]any {
	failure := map[string]any{"error": err.Error()}
	var refusal passwordRefusal
	if errors.As(err, &refusal) {
		failure["kind"] = "password"
	}
	return failure
}

func printFailure(err error) int {
	_ = json.NewEncoder(os.Stdout).Encode(failureDocument(err))
	return 125
}
