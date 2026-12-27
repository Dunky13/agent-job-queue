//! The tray follows its host (ADR 0016): the StatusNotifierWatcher can be on the bus after the app, as it is when a login
//! launch beats the desktop, and can go away and come back. The test runs the real service on the session bus the CI wraps
//! its tests in (`dbus-run-session`), with no watcher, then puts a fake one on the bus and takes it off again. Each change is
//! waited for on the service's own channel, so nothing here sleeps. A watcher alone is not a host: the tray is up only while a
//! tray host is registered with the watcher, and the second case follows that with the watcher staying on the bus.

use agent_queue::tray::{self, AgentTray};
use gio::prelude::*;
use gtk::gio;
use gtk::glib;
use std::cell::{Cell, RefCell};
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
#[test]
fn the_tray_follows_its_host() {
    the_tray_waits_for_a_watcher_that_comes_late_and_follows_it_away_and_back();
    a_watcher_without_a_host_is_no_tray_until_a_host_registers_and_again_when_it_leaves();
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
    let _ = handle.shutdown();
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
    let _ = handle.shutdown();
}
