# Phone access

Remote access starts off. In the menu-bar gear menu, open **Remote access**, set a password of at least four characters, and choose **Save password and enable**. A short word or PIN works, with no character-mix requirement. The username is `agent`.

The settings window displays the HTTPS address and certificate sharing controls:

1. Transfer the public `root.crt` certificate to your phone.
2. On Android, install it as a **CA certificate** in the system's certificate settings. Settings names vary by device; search for "CA certificate". This certificate is for HTTPS.
3. On iPhone, send `root.crt` with AirDrop or save it to Files and open it there. Install the downloaded profile under **Settings > General > VPN & Device Management**, then turn on full trust for it under **Settings > General > About > Certificate Trust Settings**.
4. Open the displayed address in your browser and sign in. Away from home, connect a VPN that routes to the Mac's home LAN. The Mac must be awake and logged in.

The dashboard has the Mac app's four sections. **Queue** shows jobs, details and logs, and reorders, starts, cancels, drains and resumes. **Learning** filters learned groups, merges and splits them and edits their minimums. **System** shows memory, CPU, the swap brake, queue advice and, while the Mac is short of resources, the names of the apps using the most. **Settings** changes the parallel limit, scheduling mode and headroom. Connection failures preserve the last data and disable mutations until a successful refresh. No router forwarding or public hosting is configured.

The remote server process provides HTTPS and Basic authentication itself, using only the Go standard library, `golang.org/x/crypto/bcrypt` and `golang.org/x/time/rate` ([ADR 0009](adr/0009-phone-access-without-caddy.md)). Only a bcrypt hash is stored. Gorilla CSRF protects mutations, and the queue API behind authentication keeps its fixed queue-control allowlist. The service keeps its private certificate authority in the same place and format earlier releases used, so existing passwords and the `root.crt` already trusted by your phone keep working. It signs a fresh 12-hour certificate for the Mac's LAN addresses and renews it well before it expires. The menu bar app runs the remote service as its own child process, so phone access is reachable only while the app is running. The app starts it at launch while access is enabled and restarts it after a failure; `agent-remote enable` only records the choice: the app starts the service when you enable access in its settings, and at its next launch. Disabling access stops only the remote service. Quitting the app stops it, and it starts again at the next launch. A failed stop remains visible as **Needs attention**.

Remote authentication admission defaults to two concurrent checks, four requests per second per socket-peer IP, a burst of 64, and at most 1,024 peer entries expiring after 600 idle seconds. Cached dashboard polls count toward the rate. A bounded queue of at most `burst` requests accommodates initial asset requests; excess work receives HTTP 429 with `Retry-After`. Forwarded headers cannot choose the rate-limit identity. The existing bcrypt cost, bounded credential cache, TLS, and CSRF protections remain in place.

Advanced automation can include this optional object in the password configuration JSON passed privately on stdin to `agent-remote configure`:

```json
"auth_admission": {
  "max_concurrent": 2,
  "requests_per_second": 4,
  "burst": 64,
  "max_peers": 1024,
  "peer_ttl_seconds": 600
}
```

The configuration input still requires `password` and accepts an optional `port`; never put the password in command-line arguments. All five admission fields are required when the object is supplied. Allowed ranges are `max_concurrent` 1-32, `requests_per_second` 0.1-100, `burst` 1-512, `max_peers` 1-65,536, and `peer_ttl_seconds` 1-86,400. The peer TTL must also be at least `burst / requests_per_second`, preventing expiry from restoring a burst before normal refill. Omitting the object preserves existing custom limits, including when the native form saves a password; an unconfigured installation uses the defaults. `agent-remote status --json` reports the effective limits as `authAdmission`. Configuration changes to enabled access use the existing ownership-checked service restart.

## Linux

The Linux app has the same page, **Phone access**, in the same order. Go decides what phone access needs: `agent-remote status --json` reports the state, the address, the certificate and, when an active firewalld or ufw will probably block the phone, a `firewall` object with Go's sentence and the commands that open the port (checked when access is enabled and when the page opens or is refreshed, not on every read; firewalld's command goes once the port is open, ufw's stays because its rules can be read only by root). Agent Queue changes no firewall; copy a command and run it yourself. The service is the app's own helper, as on the Mac: there is no systemd unit (ADR 0016), `agent-remote enable` only records the choice and the running app starts the service. Show the certificate with **Show in Files**.

## Windows

The Windows app has the same page, **Phone access**, in the same order, and a **Permissions** page. Go decides, as on the other platforms: `agent-remote status --json` reports the state, the address and the certificate, and on Windows a `firewallRule` object, which says whether Windows Firewall has the one inbound rule phone access needs (`allowed`), lacks it (`missing`), has something that defeats it (`changed`: a rule of our name that was edited, widened or duplicated and is never reported as the rule or as no rule; `blocked`: the Private profile blocks all incoming connections, Group Policy ignores local rules, or an enabled Block rule covers the port) or could not be read (`unreadable`), each with Go's sentence. It is `null` until Go has looked at the rule for the port in use: turning access on looks (and verifies what it wrote), and so does `agent-remote status --check-firewall`, which the page sends when it opens and on Refresh and which asks for no administrator rights. A plain status, which the page polls every 5 seconds, reads only what was kept. A failed `enable` keeps what it found (or forgets an older fact), and a check keeps its answer only if no change ran meanwhile.

Turning access on is the one place Windows asks for administrator approval: `agent-remote enable` runs one `runas` of the system `powershell.exe` with a fixed, encoded script (the rule's name, the port and the full path of `agent-remote.exe`, which Go refuses unless it is a port from 1024 to 65535 and a drive path), once, and none when the rule is already right or the process is already elevated. A declined prompt leaves access off and the page says so in Go's words. The page lets the app's helper supervisor start `agent-remote serve` once Go has recorded the choice; `agent-remote` never starts it itself on Windows, as on Linux. The password goes to `agent-remote configure` on standard input only. Show the certificate with **Show in Explorer**.
