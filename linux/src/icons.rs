//! The symbolic icons the app uses, and the ones it brings itself: a current Adwaita icon theme dropped many of the
//! older names (Adwaita 48 moved them to a legacy package that some distributions do not install), so the app ships
//! what it needs in its GResource instead of trusting the system theme (GNOME HIG). The host theme wins when it has a name
//! (GTK treats resource paths as a fallback), so the platform's own icon shows where there is one.
//!
//! Provenance: the ten SVGs under `data/icons` were drawn for this project on the 16 px grid, under the repository's MIT
//! licence. They are not copied or derived from Adwaita's or GNOME's icon sets (CC-BY-SA 3.0 / LGPL-3.0), whose licences
//! are not this repository's.

use gtk::gdk;
use gtk::gio;
use gtk::glib;

/// Every themed icon name the app puts on screen (the tray's own mark icons are written by `tray`).
pub const USED: [&str; 26] = [
    "computer-symbolic",
    "dialog-error-symbolic",
    "dialog-warning-symbolic",
    "document-open-symbolic",
    "document-properties-symbolic",
    "edit-copy-symbolic",
    "go-bottom-symbolic",
    "go-next-symbolic",
    "go-previous-symbolic",
    "go-top-symbolic",
    "help-about-symbolic",
    "list-add-symbolic",
    "media-playback-pause-symbolic",
    "media-playback-start-symbolic",
    "network-offline-symbolic",
    "object-select-symbolic",
    "open-menu-symbolic",
    "phone-symbolic",
    "preferences-system-symbolic",
    "preferences-system-time-symbolic",
    "process-stop-symbolic",
    "security-high-symbolic",
    "utilities-terminal-symbolic",
    "view-list-symbolic",
    "view-refresh-symbolic",
    "window-close-symbolic",
];

/// The names the app brings itself (`data/icons.gresource.xml`): a test checks each is served from the resource.
pub const BUNDLED: [&str; 10] = [
    "computer-symbolic",
    "document-properties-symbolic",
    "go-bottom-symbolic",
    "go-top-symbolic",
    "help-about-symbolic",
    "phone-symbolic",
    "preferences-system-symbolic",
    "preferences-system-time-symbolic",
    "security-high-symbolic",
    "utilities-terminal-symbolic",
];

/// The resource path the bundled icons are served from.
pub const PREFIX: &str = "/io/went/AgentQueue/icons";

/// Registers the compiled resource and adds its icons to the display's theme. Call once, after GTK is initialized.
pub fn install(display: &gdk::Display) {
    let data =
        glib::Bytes::from_static(include_bytes!(concat!(env!("OUT_DIR"), "/icons.gresource")));
    // The bytes are compiled in by build.rs: failing to read them is a broken build, not something to run without.
    let resource = gio::Resource::from_data(&data).expect("the compiled-in icon resource is valid");
    gio::resources_register(&resource);
    gtk::IconTheme::for_display(display).add_resource_path(PREFIX);
}

#[cfg(test)]
mod tests {
    use super::USED;

    /// Every `-symbolic` icon name written in the sources is in `USED`, so the GTK test that resolves them all misses none.
    #[test]
    fn used_lists_every_icon_name_in_the_sources() {
        let mut written = std::collections::BTreeSet::new();
        for file in [
            "detail",
            "general",
            "learning_page",
            "learning_page/changes",
            "pages",
            "rows",
            "scheduling",
            "system",
            "ui",
        ] {
            let source = std::fs::read_to_string(format!("src/{file}.rs")).expect("source");
            for part in source.split('"').skip(1).step_by(2) {
                if part.ends_with("-symbolic") && !part.contains(' ') {
                    written.insert(part.to_string());
                }
            }
        }
        let used: std::collections::BTreeSet<_> = USED.iter().map(|n| n.to_string()).collect();
        assert_eq!(written, used);
    }
}
