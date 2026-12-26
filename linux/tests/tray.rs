//! The tray follows its host (ADR 0016): the StatusNotifierWatcher can be on the bus after the app, as it is when a login
//! launch beats the desktop, and can go away and come back. The test runs the real service on the session bus the CI wraps
//! its tests in (`dbus-run-session`), with no watcher, then puts a fake one on the bus and takes it off again. Each change is
//! waited for on the service's own channel, so nothing here sleeps.

use agent_queue::tray::{self, AgentTray};
use gio::prelude::*;
use gtk::gio;
use gtk::glib;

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
  </interface>
</node>"#;

/// Puts a watcher on the bus that accepts every item, and tells `registered` with each item it is given. The name is
/// taken only once the object is served, as a real watcher does.
fn own_watcher(registered: async_channel::Sender<String>) -> gio::OwnerId {
    let info = gio::DBusNodeInfo::for_xml(WATCHER_XML).expect("the watcher interface");
    let interface = info.lookup_interface(WATCHER).expect("the interface");
    gio::bus_own_name(
        gio::BusType::Session,
        WATCHER,
        gio::BusNameOwnerFlags::NONE,
        move |connection, _| {
            let registered = registered.clone();
            connection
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
                .property(|_, _, _, _, property| match property {
                    "IsStatusNotifierHostRegistered" => true.to_variant(),
                    "ProtocolVersion" => 0_i32.to_variant(),
                    _ => Vec::<String>::new().to_variant(),
                })
                .build()
                .expect("the watcher object");
        },
        |_, _| {},
        |_, _| {},
    )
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

#[test]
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
    let owner = own_watcher(registered);
    assert!(next(&hosts, "the host came"), "the host came");
    let item = next(&items, "the item registered");
    assert!(item.starts_with("org.kde.StatusNotifierItem-"), "{item}");

    // It goes away and comes back, and the tray follows each time.
    gio::bus_unown_name(owner);
    assert!(!next(&hosts, "the host left"), "the host left");
    let (registered, items) = async_channel::unbounded();
    let owner = own_watcher(registered);
    assert!(next(&hosts, "the host came back"), "the host came back");
    next(&items, "the item registered again");
    gio::bus_unown_name(owner);
    let _ = handle.shutdown();
}
