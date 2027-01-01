//! The tray follows its host (ADR 0016): the StatusNotifierWatcher can be on the bus after the app, as it is when a login
//! launch beats the desktop, and can go away and come back. The test runs the real service on the session bus the CI wraps
//! its tests in (`dbus-run-session`), with no watcher, then puts a fake one on the bus and takes it off again. Each change is
//! waited for on the service's own channel, so nothing here sleeps. A watcher alone is not a host: the tray is up only while a
//! tray host is registered with the watcher, and the second case follows that with the watcher staying on the bus.
//!
//! The third case runs the real app with a stand-in `agent-heavy` beside that watcher, reads its menu as a host does
//! (`com.canonical.dbusmenu`), clicks the items and sees what each one does.

use agent_queue::tray::{self, AgentTray};
use gio::prelude::*;
use gtk::gio;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::io::{BufRead, BufReader, Write};
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::rc::Rc;

const WATCHER: &str = "org.kde.StatusNotifierWatcher";
const WATCHER_XML: &str = r#"<node>
  <interface name="org.kde.StatusNotifierWatcher">
    <method name="RegisterStatusNotifierItem"><arg type="s" name="service" direction="in"/></method>
    <method name="RegisterStatusNotifierHost"><arg type="s" name="service" direction="in"/></method>
    <property name="IsStatusNotifierHostRegistered" type="b" access="read"/>
    <property name="ProtocolVersion" type="i" access="read"/>
    <property name="RegisteredStatusNotifierItems" type="as" access="read"/>
    <signal name="StatusNotifierItemRegistered"><arg type="s"/></signal>
    <signal name="StatusNotifierItemUnregistered"><arg type="s"/></signal>
    <signal name="StatusNotifierHostRegistered"/>
    <signal name="StatusNotifierHostUnregistered"/>
  </interface>
</node>"#;

/// A watcher on the bus: the owned name, and the object it serves, which goes with it.
struct Watcher {
    owner: gio::OwnerId,
    object: Rc<RefCell<Option<(gio::DBusConnection, gio::RegistrationId)>>>,
}

impl Watcher {
    /// Takes the object down and gives the name up, as a watcher that exits does. The bus connection is shared and can
    /// outlive the name, so the object must not be left on it for the next watcher.
    fn leave(self) {
        if let Some((connection, object)) = self.object.take() {
            connection
                .unregister_object(object)
                .expect("the watcher object is taken down");
        }
        gio::bus_unown_name(self.owner);
    }
}

/// Puts a watcher on the bus that accepts every item, and tells `registered` with each item it is given. It says there is a
/// tray host while `host` is set. The name is taken only once the object is served, as a real watcher does; `named` is given
/// the connection when it is, which is where the test emits the watcher's signals from.
fn own_watcher(
    registered: async_channel::Sender<String>,
    host: Rc<Cell<bool>>,
    named: async_channel::Sender<gio::DBusConnection>,
) -> Watcher {
    let info = gio::DBusNodeInfo::for_xml(WATCHER_XML).expect("the watcher interface");
    let interface = info.lookup_interface(WATCHER).expect("the interface");
    let object = Rc::new(RefCell::new(None));
    let served = object.clone();
    let owner = gio::bus_own_name(
        gio::BusType::Session,
        WATCHER,
        gio::BusNameOwnerFlags::NONE,
        move |connection, _| {
            let registered = registered.clone();
            let host = host.clone();
            let id = connection
                .register_object("/StatusNotifierWatcher", &interface)
                .method_call(move |_, _, _, _, method, parameters, invocation| {
                    if method == "RegisterStatusNotifierItem" {
                        let item = parameters
                            .child_value(0)
                            .str()
                            .unwrap_or_default()
                            .to_string();
                        let _ = registered.send_blocking(item);
                    }
                    invocation.return_value(None);
                })
                .property(move |_, _, _, _, property| match property {
                    "IsStatusNotifierHostRegistered" => host.get().to_variant(),
                    "ProtocolVersion" => 0_i32.to_variant(),
                    _ => Vec::<String>::new().to_variant(),
                })
                .build()
                .expect("the watcher object");
            *served.borrow_mut() = Some((connection, id));
        },
        move |connection, _| {
            let _ = named.send_blocking(connection);
        },
        |_, _| {},
    );
    Watcher { owner, object }
}

/// Tells the tray service the watcher's host changed, as a real watcher does when a host registers or goes.
fn emit(connection: &gio::DBusConnection, signal: &str) {
    connection
        .emit_signal(None, "/StatusNotifierWatcher", WATCHER, signal, None)
        .expect("the watcher emits its signal");
}

/// Runs the main context until the channel has something to say, so the bus's callbacks are served while it waits. A
/// service that no longer tells its host would leave this waiting for good: the watchdog turns that into a failure that says
/// what was awaited. It is not on the way of a passing run, which ends the moment the event comes.
fn next<T>(channel: &async_channel::Receiver<T>, what: &str) -> T {
    let watchdog = async {
        glib::timeout_future_seconds(60).await;
        panic!("the tray service never told: {what}");
    };
    glib::MainContext::default().block_on(futures_lite::future::or(
        async { channel.recv().await.expect("the channel is open") },
        watchdog,
    ))
}

/// One test runs both cases, in turn on one thread: they share the bus, the watcher's name and the default main context, and
/// GIO hands what an owned name was given back to whichever thread next runs that context, which a second test thread would
/// not be.
/// How long the whole test may take; it runs in seconds.
const BOUND: std::time::Duration = std::time::Duration::from_secs(180);

/// The app the third case started, for the watchdog to end: 0 while there is none.
static APP: std::sync::atomic::AtomicI32 = std::sync::atomic::AtomicI32::new(0);

/// Every wait below is inside this one: a thread of its own ends the process when the test does not finish, and the app it
/// started with it. `next` fails sooner for what it awaits, with its name.
fn watchdog() -> std::sync::mpsc::Sender<()> {
    let (done, wait) = std::sync::mpsc::channel::<()>();
    std::thread::spawn(move || {
        if wait.recv_timeout(BOUND) == Err(std::sync::mpsc::RecvTimeoutError::Timeout) {
            eprintln!("FAILED: the tray test did not finish within {BOUND:?}");
            let app = APP.load(std::sync::atomic::Ordering::SeqCst);
            if app > 0 {
                // SAFETY: a signal to the one process this test started, by its ID, before it has been waited for.
                unsafe { libc::kill(app, libc::SIGKILL) };
            }
            std::process::exit(101);
        }
    });
    done
}

#[test]
fn the_tray_follows_its_host() {
    let _done = watchdog();
    the_tray_waits_for_a_watcher_that_comes_late_and_follows_it_away_and_back();
    a_watcher_without_a_host_is_no_tray_until_a_host_registers_and_again_when_it_leaves();
    the_menu_of_the_real_app_says_and_does_what_it_should();
}

fn the_tray_waits_for_a_watcher_that_comes_late_and_follows_it_away_and_back() {
    let (events, _events) = async_channel::unbounded();
    let (host, hosts) = async_channel::unbounded();
    // No watcher on this bus yet: the service starts anyway, as a login launch must, and says the host is absent.
    let (handle, host_is_up) = tray::spawn(AgentTray::new(events, String::new(), host))
        .expect("a tray starts without a watcher");
    assert!(!host_is_up, "there was no host at the start");
    assert!(
        !next(&hosts, "the host as absent at the start"),
        "the service told the host as absent"
    );

    // The watcher appears: the tray is told, and registers its item with it.
    let (registered, items) = async_channel::unbounded();
    let (named, _named) = async_channel::unbounded();
    let owner = own_watcher(registered, Rc::new(Cell::new(true)), named);
    assert!(next(&hosts, "the host came"), "the host came");
    let item = next(&items, "the item registered");
    assert!(item.starts_with("org.kde.StatusNotifierItem-"), "{item}");

    // It goes away and comes back, and the tray follows each time.
    owner.leave();
    assert!(!next(&hosts, "the host left"), "the host left");
    let (registered, items) = async_channel::unbounded();
    let (named, _named) = async_channel::unbounded();
    let owner = own_watcher(registered, Rc::new(Cell::new(true)), named);
    assert!(next(&hosts, "the host came back"), "the host came back");
    next(&items, "the item registered again");
    owner.leave();
    handle.shutdown().wait();
}

fn a_watcher_without_a_host_is_no_tray_until_a_host_registers_and_again_when_it_leaves() {
    // The watcher is on the bus before the tray and has no host: the item registers, but nothing would show it.
    let host = Rc::new(Cell::new(false));
    let (registered, items) = async_channel::unbounded();
    let (named, named_inbox) = async_channel::unbounded();
    let owner = own_watcher(registered, host.clone(), named);
    let connection = next(&named_inbox, "the watcher's name");

    // The service starts in its own thread, because the watcher is served by this one while `spawn` waits for it.
    let (events, _events) = async_channel::unbounded();
    let (host_told, hosts) = async_channel::unbounded();
    let (started, started_inbox) = async_channel::unbounded();
    std::thread::spawn(move || {
        let tray = AgentTray::new(events, String::new(), host_told);
        let _ = started.send_blocking(tray::spawn(tray).map_err(|error| error.to_string()));
    });
    let (handle, host_is_up) = next(&started_inbox, "the tray to start")
        .expect("a tray starts beside a watcher with no host");
    assert!(!host_is_up, "a watcher with no host is no host");
    assert!(
        !next(&hosts, "the host as absent at the start"),
        "the service told the host as absent"
    );
    let item = next(&items, "the item registered");
    assert!(item.starts_with("org.kde.StatusNotifierItem-"), "{item}");

    // A host registers with the watcher, which stays: the tray is up.
    host.set(true);
    emit(&connection, "StatusNotifierHostRegistered");
    assert!(next(&hosts, "the host registered"), "the host registered");

    // The host unregisters, which is a restarting shell: the tray falls back.
    host.set(false);
    emit(&connection, "StatusNotifierHostUnregistered");
    assert!(
        !next(&hosts, "the host unregistered"),
        "the host unregistered"
    );
    owner.leave();
    handle.shutdown().wait();
}

/// One menu entry as a host draws it.
#[derive(Debug, Clone, PartialEq)]
enum Entry {
    /// A line to read: it cannot be chosen.
    Line(String),
    Item(String),
    Separator,
}

fn line(text: &str) -> Entry {
    Entry::Line(text.into())
}

fn item(text: &str) -> Entry {
    Entry::Item(text.into())
}

/// The app's menu over D-Bus: every signal of it says to read it again.
struct Menu {
    connection: gio::DBusConnection,
    service: String,
    changed: async_channel::Receiver<()>,
    _signals: gio::SignalSubscription,
}

impl Menu {
    fn of(connection: gio::DBusConnection, service: String) -> Self {
        let (tell, changed) = async_channel::unbounded();
        let signals = connection.subscribe_to_signal(
            None,
            Some("com.canonical.dbusmenu"),
            None,
            Some("/MenuBar"),
            None,
            gio::DBusSignalFlags::NONE,
            move |_| {
                let _ = tell.send_blocking(());
            },
        );
        Self {
            connection,
            service,
            changed,
            _signals: signals,
        }
    }

    fn call(&self, method: &str, arguments: glib::Variant) -> glib::Variant {
        glib::MainContext::default()
            .block_on(self.connection.call_future(
                Some(&self.service),
                "/MenuBar",
                "com.canonical.dbusmenu",
                method,
                Some(&arguments),
                None,
                gio::DBusCallFlags::NONE,
                -1,
            ))
            .unwrap_or_else(|error| panic!("{method}: {error}"))
    }

    /// The items in order, with the ID a click names.
    fn read(&self) -> Vec<(i32, Entry)> {
        let reply = self.call(
            "GetLayout",
            (0_i32, -1_i32, Vec::<String>::new()).to_variant(),
        );
        let children = reply.child_value(1).child_value(2);
        (0..children.n_children())
            .map(|index| {
                let node = children.child_value(index).child_value(0);
                let id = node.child_value(0).get::<i32>().expect("an id");
                let properties = glib::VariantDict::new(Some(&node.child_value(1)));
                let text = |name: &str| properties.lookup::<String>(name).expect("a string");
                let on = |name: &str| {
                    properties
                        .lookup::<bool>(name)
                        .expect("a boolean")
                        .unwrap_or(true)
                };
                assert!(on("visible"), "nothing in the menu is hidden");
                let label = text("label").unwrap_or_default();
                let entry = if text("type").as_deref() == Some("separator") {
                    Entry::Separator
                } else if on("enabled") {
                    Entry::Item(label)
                } else {
                    Entry::Line(label)
                };
                (id, entry)
            })
            .collect()
    }

    /// Waits until the menu is exactly `want`, reading it again at each of its signals.
    fn shows(&self, what: &str, want: &[Entry]) {
        loop {
            let now: Vec<Entry> = self.read().into_iter().map(|(_, entry)| entry).collect();
            if now == want {
                return;
            }
            next(
                &self.changed,
                &format!("{what}; the menu last read {now:#?}"),
            );
        }
    }

    /// A property of the item itself, as a host reads it.
    fn property(&self, name: &str) -> glib::Variant {
        glib::MainContext::default()
            .block_on(self.connection.call_future(
                Some(&self.service),
                "/StatusNotifierItem",
                "org.freedesktop.DBus.Properties",
                "Get",
                Some(&("org.kde.StatusNotifierItem", name).to_variant()),
                None,
                gio::DBusCallFlags::NONE,
                -1,
            ))
            .unwrap_or_else(|error| panic!("{name}: {error}"))
            .child_value(0)
            .as_variant()
            .expect("a property is a variant")
    }

    fn status(&self) -> String {
        self.property("Status").get().expect("a string")
    }

    fn icon(&self) -> String {
        self.property("IconName").get().expect("a string")
    }

    /// The tooltip's title: its third member.
    fn tooltip(&self) -> String {
        self.property("ToolTip")
            .child_value(2)
            .get()
            .expect("a string")
    }

    fn click(&self, label: &str) {
        let (id, _) = self
            .read()
            .into_iter()
            .find(|(_, entry)| *entry == item(label))
            .unwrap_or_else(|| panic!("no item {label}"));
        self.call(
            "Event",
            (id, "clicked", 0_i32.to_variant(), 0_u32).to_variant(),
        );
    }
}

/// The app process and its scratch directory.
struct App {
    child: Child,
    dir: PathBuf,
}

impl Drop for App {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

/// The lines written to `from` (the app's output, or a FIFO opened again after each writer), on a channel.
fn lines_of(
    open: impl Fn() -> Option<Box<dyn std::io::Read>> + Send + 'static,
) -> async_channel::Receiver<String> {
    let (tell, lines) = async_channel::unbounded();
    std::thread::spawn(move || {
        while let Some(from) = open() {
            for line in BufReader::new(from).lines() {
                let Ok(line) = line else { return };
                if tell.send_blocking(line).is_err() {
                    return;
                }
            }
        }
    });
    lines
}

/// `supervise` says what the test writes to `say`, and passes each command it is given on to `heard`. Setup refuses until the
/// test makes `cleared`.
fn stand_in(dir: &Path) {
    let fixtures = Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures");
    let script = format!(
        r#"#!/bin/sh
d='{dir}'
case "$1" in
setup)
  if [ -e "$d/cleared" ]; then echo '{{"schemaVersion":1,"action":"none"}}'
  else echo '{{"schemaVersion":1,"action":"ask","reason":"Review it","issues":[{{"id":"queue-holder","title":"Review the running queue process","detail":"Quit that process.","actions":[]}}]}}'; fi ;;
version) echo 7 ;;
status) [ -e "$d/down" ] && exit 1; cat "$d/status.json" ;;
resume|undrain) echo "$*" >"$d/heard"; echo '{{"message":"Done."}}' ;;
update-check) cat '{fixtures}/update-check-available-linux.json' ;;
supervise)
  cat <>"$d/say" &
  say=$!
  echo '{{"type":"startup","state":"starting"}}'
  while read -r command; do
    echo "$command" >"$d/heard"
  done
  kill $say ;;
*) exit 9 ;;
esac
"#,
        dir = dir.display(),
        fixtures = fixtures.display(),
    );
    let path = dir.join("agent-heavy");
    std::fs::write(&path, script).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    for fifo in ["say", "heard"] {
        let made = Command::new("mkfifo").arg(dir.join(fifo)).status().unwrap();
        assert!(made.success());
    }
}

fn the_menu_of_the_real_app_says_and_does_what_it_should() {
    let (registered, items) = async_channel::unbounded();
    let (named, named_inbox) = async_channel::unbounded();
    let owner = own_watcher(registered, Rc::new(Cell::new(true)), named);
    let connection = next(&named_inbox, "the watcher's name");

    let dir = std::env::temp_dir().join(format!("agent-queue-tray-{}", std::process::id()));
    std::fs::create_dir_all(dir.join("state/agent-queue")).unwrap();
    // Automatic checks are on and none was made, so one is made at once.
    std::fs::write(
        dir.join("state/agent-queue/updates.json"),
        r#"{"automatic":true}"#,
    )
    .unwrap();
    stand_in(&dir);
    let fixture = std::fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR")).join("../native/tests/fixtures/queue.json"),
    )
    .expect("fixture");
    let fixture: serde_json::Value = serde_json::from_slice(&fixture).expect("fixture parses");
    let effect = fixture["queue"]["actions"]["drain"]["effect"]
        .as_str()
        .expect("the drain's effect")
        .to_string();
    // Written beside and renamed, so a poll never reads half a status.
    let status_path = dir.join("status.json");
    let status = move |change: &dyn Fn(&mut serde_json::Value)| {
        let mut next = fixture.clone();
        change(&mut next);
        let scratch = status_path.with_extension("new");
        std::fs::write(&scratch, next.to_string()).unwrap();
        std::fs::rename(&scratch, &status_path).unwrap();
    };
    status(&|_| {});
    let mut child = Command::new(env!("CARGO_BIN_EXE_agent-queue"))
        .args(["--background", "--debug-requests"])
        .env("AGENT_QUEUE_HEAVY", dir.join("agent-heavy"))
        .env("XDG_CONFIG_HOME", dir.join("config"))
        .env("XDG_STATE_HOME", dir.join("state"))
        .env("XDG_RUNTIME_DIR", &dir)
        .env("GSK_RENDERER", "cairo")
        .env("GTK_A11Y", "none")
        .stdout(Stdio::piped())
        .spawn()
        .expect("the app starts");
    APP.store(
        i32::try_from(child.id()).expect("a process id"),
        std::sync::atomic::Ordering::SeqCst,
    );
    let stdout = std::sync::Mutex::new(child.stdout.take());
    let said = lines_of(move || {
        stdout
            .lock()
            .unwrap()
            .take()
            .map(|out| Box::new(out) as Box<dyn std::io::Read>)
    });
    let mut app = App { child, dir };
    let heard_path = app.dir.join("heard");
    let heard = lines_of(move || {
        std::fs::File::open(&heard_path)
            .ok()
            .map(|fifo| Box::new(fifo) as Box<dyn std::io::Read>)
    });
    let say_path = app.dir.join("say");
    // Opened for reading too, so that opening does not wait for `supervise`, and what is said before it starts is kept.
    let say = std::fs::OpenOptions::new()
        .read(true)
        .write(true)
        .open(&say_path)
        .unwrap();
    let say = |line: &str| writeln!(&say, "{line}").unwrap();

    let menu = Menu::of(connection.clone(), next(&items, "the app's tray item"));
    // The queue's summary, the window's items and Quit are in every state; `head` is what the helpers add above them and
    // `queue` what the reading says.
    let framed = |head: &[Entry], queue: &[Entry]| {
        let mut all = head.to_vec();
        all.extend_from_slice(queue);
        all.extend([
            Entry::Separator,
            item("Open window"),
            line("Agent Queue 0.1.0 · build 7 is available"),
            item("Settings…"),
            Entry::Separator,
            line(agent_queue::QUIT_EXPLANATION),
            item("Quit"),
        ]);
        all
    };
    let jobs = [
        item("Fixture validation · Running"),
        item("QA session · Leased"),
        item("1 job waiting"),
    ];
    let mut read = vec![
        line("Running · 1 running · 1 lease · 1 waiting"),
        item("Over headroom"),
        item("Swap brake"),
    ];
    read.extend_from_slice(&jobs);
    let whole = |head: &[Entry]| framed(head, &read);

    menu.shows(
        "a setup requirement",
        &whole(&[
            line("Setup needs attention: Review it"),
            item("Retry"),
            Entry::Separator,
        ]),
    );

    // The requirement clears, Retry asks again, and the helpers start.
    std::fs::write(app.dir.join("cleared"), "").unwrap();
    menu.click("Retry");
    menu.shows("starting", &whole(&[line("Starting…"), Entry::Separator]));

    say(r#"{"type":"startup","state":"failed","message":"Cannot start the queue."}"#);
    menu.shows(
        "failed",
        &whole(&[
            line("Cannot start the queue."),
            item("Retry"),
            Entry::Separator,
        ]),
    );
    menu.click("Retry");
    assert_eq!(next(&heard, "the retry"), r#"{"command":"retry"}"#);

    say(r#"{"type":"startup","state":"ready"}"#);
    menu.shows("ready", &whole(&[]));

    // A helper that finishes while the app stays, as when phone access is turned off, is waited for by nobody: Go would
    // refuse `stop-waiting`, so nothing is offered. The failure after it shows the app has read that line.
    say(r#"{"type":"helper","helper":"remote","phase":"stopping"}"#);
    say(r#"{"type":"startup","state":"failed","message":"Later."}"#);
    menu.shows(
        "a helper stopping on its own",
        &whole(&[line("Later."), item("Retry"), Entry::Separator]),
    );
    say(r#"{"type":"helper","helper":"remote","phase":"stopped"}"#);
    say(r#"{"type":"startup","state":"ready"}"#);
    menu.shows("ready again", &whole(&[]));

    // The request log also says the notifications sent, whenever their checks end: they are kept aside.
    let notified = RefCell::new(Vec::new());
    let request = |what: &str| loop {
        let line = next(&said, what);
        if !line.starts_with("request: notification ") {
            break line;
        }
        notified.borrow_mut().push(line);
    };

    // What the login launch itself asked for.
    assert_eq!(request("the launch"), "request: background");
    menu.click("Open window");
    assert_eq!(request("the window"), "request: present");
    menu.click("Settings…");
    assert_eq!(request("the settings"), "request: settings General");

    // A running job opens its detail, and a pressure note the System page.
    menu.click("Fixture validation · Running");
    assert_eq!(request("the job"), "request: job 1");
    menu.click("Swap brake");
    assert_eq!(request("the note"), "request: page System");

    // The icon and the tooltip follow the Mac's rule: attention under pressure, else the queue's own mark.
    assert_eq!(menu.icon(), "agent-queue-attention-symbolic");
    // Pressure changes the picture alone.
    assert_eq!(menu.status(), "Active");
    assert_eq!(
        menu.tooltip(),
        "Agent Queue, 2 running, 1 waiting, over headroom, swap brake"
    );

    // Paused, with failures and no pressure: Resume is offered and the failures are said.
    status(&|next| {
        next["scheduler"]["notes"] = serde_json::json!([]);
        next["queue"]["mark"] = "paused".into();
        next["queue"]["statusWord"] = "Paused".into();
        next["queue"]["pausedText"] = "The queue reopened paused.".into();
        next["queue"]["recentFailures"] = 2.into();
        next["queue"]["actions"]["resume"] = serde_json::json!({"enabled": true, "visible": true});
    });
    let mut paused = vec![
        line("Paused · 1 running · 1 lease · 1 waiting"),
        line("The queue reopened paused."),
        item("Resume queue"),
    ];
    paused.extend_from_slice(&jobs);
    paused.push(item("2 failed recently"));
    menu.shows("paused", &framed(&[], &paused));
    assert_eq!(menu.icon(), "agent-queue-paused-symbolic");
    assert_eq!(menu.tooltip(), "Agent Queue, paused, 2 running, 1 waiting");
    menu.click("2 failed recently");
    assert_eq!(request("the failures"), "request: finished");
    menu.click("Resume queue");
    assert_eq!(next(&heard, "the resume"), "resume --json");

    // Draining, and then with a drain file that cannot be trusted: each says why, and each has its words to end it.
    for (error, words, mark) in [
        (None, "Stop draining", "Draining"),
        (
            Some("The drain file cannot be trusted."),
            "Remove drain file",
            "Attention",
        ),
    ] {
        status(&|next| {
            next["scheduler"]["notes"] = serde_json::json!([]);
            next["queue"]["mark"] = mark.to_lowercase().into();
            next["queue"]["statusWord"] = mark.into();
            next["queue"]["actions"]["undrain"] =
                serde_json::json!({"enabled": true, "visible": true});
            if let Some(error) = error {
                next["queue"]["drainError"] = error.into();
            } else {
                next["queue"]["drainUntil"] = "never".into();
            }
        });
        let banner = match error {
            Some(error) => error.to_string(),
            None => agent_queue::words::drain_banner(
                Some("never"),
                None,
                effect.as_str(),
                0.0,
                agent_queue::words::Style::platform(),
            ),
        };
        let mut draining = vec![
            line(&format!("{mark} · 1 running · 1 lease · 1 waiting")),
            line(&banner),
            item(words),
        ];
        draining.extend_from_slice(&jobs);
        menu.shows(words, &framed(&[], &draining));
        menu.click(words);
        assert_eq!(next(&heard, words), "undrain --keep-paused --json");
    }
    status(&|next| {
        next["scheduler"]["notes"] = serde_json::json!([]);
        next["queue"]["mark"] = "paused".into();
        next["queue"]["statusWord"] = "Paused".into();
        next["queue"]["pausedText"] = "The queue reopened paused.".into();
        next["queue"]["recentFailures"] = 2.into();
        next["queue"]["actions"]["resume"] = serde_json::json!({"enabled": true, "visible": true});
    });
    menu.shows("paused again", &framed(&[], &paused));

    // A queue that cannot be reached: attention, said, and nothing offered that would change it.
    std::fs::write(app.dir.join("down"), "").unwrap();
    let mut unreachable = vec![line("Connection interrupted")];
    unreachable.extend(paused.iter().map(|entry| match entry {
        Entry::Item(text) if text == "Resume queue" => line(text),
        other => other.clone(),
    }));
    menu.shows("unreachable", &framed(&[], &unreachable));
    assert_eq!(menu.icon(), "agent-queue-attention-symbolic");
    assert_eq!(menu.status(), "NeedsAttention");
    assert_eq!(
        menu.tooltip(),
        "Agent Queue, 2 running, 1 waiting, queue unavailable"
    );
    std::fs::remove_file(app.dir.join("down")).unwrap();
    status(&|_| {});
    menu.shows("reachable again", &whole(&[]));

    menu.click("Quit");
    assert_eq!(next(&heard, "the helpers' stop"), r#"{"command":"stop"}"#);
    // While everything stops, Go accepts it: offered, and it reaches `supervise`.
    say(r#"{"type":"helper","helper":"queue","phase":"stopping"}"#);
    menu.shows(
        "finishing",
        &whole(&[item("Stop waiting"), Entry::Separator]),
    );
    menu.click("Stop waiting");
    assert_eq!(
        next(&heard, "stop waiting"),
        r#"{"command":"stop-waiting"}"#
    );
    say(r#"{"type":"stopped"}"#);
    // The app's output closes when it ends.
    while let Ok(line) = glib::MainContext::default().block_on(said.recv()) {
        notified.borrow_mut().push(line);
    }
    // The update notification, once, with About and updates behind its click.
    assert_eq!(
        *notified.borrow(),
        [
            "request: notification update-available opens page About and updates",
            "request: notification update-available withdrawn",
        ]
    );
    assert!(app.child.wait().expect("the app ends").success());
    APP.store(0, std::sync::atomic::Ordering::SeqCst);
    owner.leave();
}
