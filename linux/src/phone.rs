//! Settings > Phone access: the Mac's `RemoteAccessSettings` (`native/Settings/RemoteAccess.swift`). A switch for phone access with
//! its state, the sign-in (the username and a new password), and the address with the four steps that get the certificate onto
//! the phone. Go decides everything that is not layout (ADR 0014): `agent-remote status --json` says whether access is on and
//! serving, the address (its LAN host, chosen when access was enabled), the certificate and, on Linux, whether a host firewall
//! will probably block the phone and what its owner can run. The shell asks, shows the answer and sends `enable`, `disable` and
//! `configure`; it never finds an address, makes a certificate or touches a firewall. The service itself is the app's helper:
//! once Go has recorded the choice, the window tells the helper supervisor (`Control::PhoneAccess`), as the Mac's store does.

use crate::agents::{escape, find_switch};
use crate::client::ClientError;
use crate::model::Tone;
use crate::pages::Page;
use crate::style;
use crate::system::AccessibleName;
use crate::system::{Notice, announce, caption};
use adw::prelude::*;
use gtk::glib;
use std::cell::{Cell, RefCell};
use std::collections::HashSet;
use std::rc::Rc;

/// The Mac's words, as `ui-copy.json` has them under `phonePage`; the rest are this platform's own and wait for the owner's review
/// (the handoff lists them).
pub mod copy {
    pub const ACCESS: &str = "Remote access";
    pub const ALLOW: &str = "Allow phone access";
    pub const LOADING: &str = "Loading status…";
    pub const UNAVAILABLE: &str = "Status unavailable";
    pub const APPLYING: &str = "Applying settings…";
    pub const ATTENTION: &str = "Needs attention";
    pub const RUNNING: &str = "Available over HTTPS on your home LAN";
    pub const WAITING: &str = "Enabled, waiting for the HTTPS service";
    pub const OFF: &str = "Off";
    pub const SET_PASSWORD: &str =
        "Set a password below to enable access. Remote access starts turned off.";
    pub const ENABLED: &str = "Remote access enabled.";
    pub const DISABLED: &str = "Remote access disabled. Local jobs continue running.";
    pub const SAVED_ENABLED: &str = "Password saved and remote access enabled.";
    pub const UPDATED: &str = "Remote access password updated.";
    pub const SIGN_IN: &str = "Phone sign-in";
    pub const USERNAME: &str = "Username";
    pub const NEW_PASSWORD: &str = "New password";
    pub const HINT: &str = "At least 4 characters";
    pub const NO_SPECIAL: &str = "No special characters required.";
    pub const UPDATE: &str = "Update password";
    pub const SAVE_ENABLE: &str = "Save password and enable";
    pub const CONNECT: &str = "Connect from your phone";
    pub const NO_ADDRESS: &str = "The phone address appears after setup.";
    pub const COPY_ADDRESS: &str = "Copy address";
    pub const OPEN: &str = "Open";
    /// The four steps, as the Mac words them: the title and what it explains.
    pub const STEPS: [(&str, &str); 4] = [
        (
            "Transfer the certificate to your phone",
            "Send public root.crt to Android over USB or your preferred file transfer, or to iPhone with AirDrop or Files. Use Share certificate or Show in Finder below.",
        ),
        (
            "On Android, install it as a CA certificate",
            "Go to Settings > Security & privacy > More security settings > Encryption & credentials > Install a certificate > CA certificate. Select root.crt and confirm your PIN. Labels vary by device; search Settings for CA certificate. Choose CA certificate for HTTPS.",
        ),
        (
            "On iPhone, install and trust the profile",
            "Open root.crt from AirDrop or Files. Install the downloaded profile under Settings > General > VPN & Device Management, then turn on full trust for it under Settings > General > About > Certificate Trust Settings.",
        ),
        (
            "Open the address and sign in",
            "Open the address above in Chrome, Safari or your browser. Sign in as agent with your saved password.",
        ),
    ];
    pub const VPN: &str = "Your existing VPN must route to the home LAN. Use the same address while connected to that VPN.";

    /// Linux only. The Mac sends the certificate with a share sheet and shows it in Finder; here the file manager shows it, and
    /// the sentence names that button. AirDrop is not something a Linux computer can send with.
    pub const SHOW: &str = "Show in Files";
    pub const FIRST_STEP: &str = "Send the public root.crt to your phone over USB or your preferred file transfer. Use Show in Files below to find it.";
    /// The entry row takes no placeholder, so the Mac's placeholder and its note are one caption under it.
    pub const PASSWORD_NOTE: &str = "At least 4 characters. No special characters required.";
    pub const ADDRESS: &str = "Address";
    pub const ADDRESS_COPIED: &str = "Address copied";
    pub const COPY_COMMAND: &str = "Copy command";
    pub const COMMAND_COPIED: &str = "Command copied";
    pub const FIREWALL: &str = "Firewall";
    pub const UNEXPECTED: &str = "Phone access returned an answer this app does not understand.";
    pub const RECORDED: &str = "A recorded status cannot change phone access.";
    pub const READER_STOPPED: &str = "The phone access reader stopped unexpectedly.";
    pub const CHANGE_STOPPED: &str = "The change stopped unexpectedly.";
}

/// What Go says of the authentication admission limits the service enforces. The page shows none of it; it is declared so that a
/// field Go adds or renames is a contract error, not something skipped.
#[derive(Debug, Clone, PartialEq, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Admission {
    pub max_concurrent: u32,
    pub requests_per_second: f64,
    pub burst: u32,
    pub max_peers: u32,
    pub peer_ttl_seconds: u32,
}

/// A host firewall that will probably block the phone: Go's sentence and the commands its owner can run to open the port.
#[derive(Debug, Clone, PartialEq, Eq, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Firewall {
    pub message: String,
    pub commands: Vec<String>,
}

/// Go's answer to `agent-remote status`, `enable`, `disable` and `configure`.
#[derive(Debug, Clone, PartialEq, serde::Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
pub struct Status {
    pub auth_admission: Admission,
    pub certificate_path: String,
    pub configured: bool,
    pub enabled: bool,
    pub error: Option<String>,
    pub firewall: Option<Firewall>,
    pub port: u32,
    pub running: bool,
    pub url: String,
    pub username: String,
}

fn plain(text: &str, limit: usize) -> bool {
    !text.is_empty() && text.chars().count() <= limit && text.chars().all(|c| !c.is_control())
}

/// Parses Go's answer strictly, and refuses an answer that cannot be true: serving while off, on with no password, an address
/// before there is any setup, one that is not an HTTPS address of this service, or text that is not text.
pub fn parse(bytes: &[u8]) -> Result<Status, ClientError> {
    let status: Status =
        serde_json::from_slice(bytes).map_err(|e| ClientError::Contract(e.to_string()))?;
    // The Mac needs an https address with a host; this also needs it to be this service's own: its port, the root path, and no
    // account, query or fragment that could lead somewhere else.
    let address_fits = if status.url.is_empty() {
        !status.configured
    } else {
        status.configured
            && plain(&status.url, 300)
            && !status.url.contains(char::is_whitespace)
            && glib::Uri::parse(&status.url, glib::UriFlags::NONE).is_ok_and(|uri| {
                uri.scheme() == "https"
                    && uri.host().is_some_and(|host| !host.is_empty())
                    && i64::from(uri.port()) == i64::from(status.port)
                    && uri.path() == "/"
                    && uri.userinfo().is_none()
                    && uri.query().is_none()
                    && uri.fragment().is_none()
            })
    };
    let fits = (1024..=65535).contains(&status.port)
        && (!status.running || status.enabled)
        && (!status.enabled || status.configured)
        && address_fits
        && plain(&status.username, 64)
        && (status.certificate_path.is_empty()
            || (status.certificate_path.starts_with('/') && plain(&status.certificate_path, 4096)))
        && status.error.as_deref().is_none_or(|e| plain(e, 4000))
        && status.firewall.as_ref().is_none_or(|f| {
            plain(&f.message, 400)
                && (1..=4).contains(&f.commands.len())
                && f.commands.iter().all(|c| plain(c, 400))
        });
    if fits {
        Ok(status)
    } else {
        // The answer is not one this app believes: a break of the contract, whatever words the page then uses (`copy::UNEXPECTED`).
        Err(ClientError::Contract(
            "a value this answer cannot have".into(),
        ))
    }
}

/// What the page says of a failure: Go's and the system's words as they are, and for an answer this app does not understand the
/// page's own sentence (a contract break is classed as one, and the queue's wording would name the wrong thing).
pub fn words(error: &ClientError) -> String {
    match error {
        ClientError::Contract(_) => copy::UNEXPECTED.to_string(),
        other => other.to_string(),
    }
}

/// The input of `agent-remote configure`: the password as JSON for a private pipe, never an argument or a variable.
pub fn configuration(password: &str) -> Vec<u8> {
    serde_json::to_vec(&serde_json::json!({ "password": password }))
        .expect("a string is always JSON")
}

/// The password in what `configure` was given.
pub fn password_in(input: &[u8]) -> Option<String> {
    serde_json::from_slice::<serde_json::Value>(input)
        .ok()?
        .get("password")?
        .as_str()
        .map(String::from)
}

/// What a controller's own raw output may say: never the password, nor any run of four or more of its characters (a controller
/// that echoes it cut off, or in pieces); a password shorter than four is replaced whole. One pass over the text, linear in it
/// and in the password. Go's own sentences are not passed through this: Go never echoes the password (a Go test pins it), and
/// replacing letters in them garbles the only feedback on a refused password.
pub fn redact(text: &str, password: &str) -> String {
    const RUN: usize = 4;
    let secret: Vec<char> = password.chars().collect();
    if secret.is_empty() {
        return text.to_string();
    }
    let chars: Vec<char> = text.chars().collect();
    let mut covered = vec![false; chars.len()];
    let width = secret.len().min(RUN);
    // A short password is one window; a longer one is every window of four of its characters.
    let windows: HashSet<&[char]> = if secret.len() < RUN {
        HashSet::from([&secret[..]])
    } else {
        secret.windows(RUN).collect()
    };
    for start in 0..(chars.len() + 1).saturating_sub(width) {
        if windows.contains(&chars[start..start + width]) {
            covered[start..start + width].fill(true);
        }
    }
    let mut out = String::with_capacity(text.len());
    for (index, character) in chars.iter().enumerate() {
        if !covered[index] {
            out.push(*character);
        } else if index == 0 || !covered[index - 1] {
            out.push_str("[redacted]");
        }
    }
    out
}

/// What the page is waiting for.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Busy {
    #[default]
    No,
    /// A read of the status: the page's first, a poll or a Refresh.
    Reading,
    /// An enable, a disable or a configure.
    Changing,
}

/// Everything the page shows, kept by the window (the Mac's `RemoteAccessStore`).
#[derive(Debug, Default)]
pub struct State {
    pub status: Option<Status>,
    pub busy: Busy,
    /// A failure of the controller itself; the status carries its own (`Status::error`) and wins, as on the Mac.
    pub error: Option<String>,
    pub notice: Option<String>,
    /// The failure is about the password field: a refused password, so the field is marked and a screen reader hears why.
    pub error_about_password: bool,
    /// The position the person gave the switch while Go works on it, shown until Go answers (the Agents page does the same).
    pub pending: Option<bool>,
    pub error_event: u64,
    pub notice_event: u64,
    told_error: Option<String>,
    told_notice: Option<String>,
}

pub struct View<'a> {
    pub status: Option<&'a Status>,
    pub busy: Busy,
    pub error: Option<&'a str>,
    pub notice: Option<&'a str>,
    pub pending: Option<bool>,
    pub error_about_password: bool,
    pub error_event: u64,
    pub notice_event: u64,
}

impl State {
    pub fn effective_error(&self) -> Option<&str> {
        self.status
            .as_ref()
            .and_then(|s| s.error.as_deref())
            .or(self.error.as_deref())
    }

    /// A sentence is announced once per event, so a failure that comes back after it was cleared is heard again: this bumps
    /// the events whenever what is shown differs from what was last shown.
    pub fn settle_events(&mut self) {
        let error = self.effective_error().map(str::to_string);
        if error != self.told_error {
            self.error_event += 1;
            self.told_error = error;
        }
        let notice = self.shown_notice().map(str::to_string);
        if notice != self.told_notice {
            self.notice_event += 1;
            self.told_notice = notice;
        }
    }

    /// The Mac shows the good news only while nothing needs attention.
    fn shown_notice(&self) -> Option<&str> {
        self.notice
            .as_deref()
            .filter(|_| self.effective_error().is_none())
    }

    pub fn view(&self) -> View<'_> {
        View {
            status: self.status.as_ref(),
            busy: self.busy,
            error: self.effective_error(),
            notice: self.shown_notice(),
            pending: self.pending,
            // Only a failure of the controller is about the password: the status' own error is the service's.
            error_about_password: self.error_about_password
                && self.status.as_ref().is_none_or(|s| s.error.is_none()),
            error_event: self.error_event,
            notice_event: self.notice_event,
        }
    }
}

/// The word beside the switch and its tone: the Mac's `statusLabel` and `statusColor`.
pub fn state_word(view: &View) -> (&'static str, Tone) {
    let status = view.status;
    let tone = if view.error.is_some() {
        Tone::Caution
    } else if status.is_some_and(|s| s.running) {
        Tone::Positive
    } else if status.is_some_and(|s| s.enabled) {
        Tone::Caution
    } else {
        Tone::Neutral
    };
    let word = if view.error.is_some() {
        copy::ATTENTION
    } else if view.busy == Busy::Changing {
        copy::APPLYING
    } else {
        match status {
            None if view.busy == Busy::Reading => copy::LOADING,
            None => copy::UNAVAILABLE,
            Some(s) if s.running => copy::RUNNING,
            Some(s) if s.enabled => copy::WAITING,
            Some(_) => copy::OFF,
        }
    };
    (word, tone)
}

/// What the page asks of the window.
pub struct Hooks {
    /// The person turned the switch.
    pub enable: Rc<dyn Fn(bool)>,
    /// The person saved a password; true when the window took it, so the field is emptied.
    pub save: Rc<dyn Fn(String) -> bool>,
    /// Put this text on the clipboard and say so with this sentence.
    pub copy: Rc<dyn Fn(String, &'static str)>,
    /// Open this address in the browser.
    pub open: Rc<dyn Fn(String)>,
    /// Show this file in the file manager.
    pub reveal: Rc<dyn Fn(String)>,
}

struct Step {
    row: adw::ActionRow,
}

pub struct Phone {
    pub page: adw::PreferencesPage,
    switch: adw::SwitchRow,
    word: gtk::Label,
    set_password: gtk::Label,
    error_group: adw::PreferencesGroup,
    error: Notice,
    notice_group: adw::PreferencesGroup,
    notice: Notice,
    username: adw::ActionRow,
    password: adw::PasswordEntryRow,
    save: gtk::Button,
    address_row: adw::ActionRow,
    copy_address: gtk::Button,
    open_address: gtk::Button,
    no_address: gtk::Label,
    steps: Vec<Step>,
    reveal: gtk::Button,
    firewall: adw::PreferencesGroup,
    commands: RefCell<Vec<adw::ActionRow>>,
    /// The address and the certificate Go named, and the status as last shown: what the buttons act on.
    shown: RefCell<Option<Status>>,
    busy: Cell<Busy>,
    /// The name and description last given to the switch row, for the tests (GTK has no getter).
    spoken: RefCell<(String, String)>,
    /// The switch set by the window, not by the person.
    syncing: Cell<bool>,
    told: RefCell<Vec<String>>,
    hooks: Hooks,
}

fn tone_word(label: &gtk::Label, tone: Tone) {
    for class in [Tone::Positive, Tone::Neutral, Tone::Caution] {
        label.remove_css_class(&style::tone_class(class));
    }
    label.add_css_class(&style::tone_class(tone));
}

impl Phone {
    pub fn new(hooks: Hooks) -> Rc<Self> {
        let page = adw::PreferencesPage::new();
        page.set_description(Page::PhoneAccess.subtitle());

        // Remote access: the switch with its state, the first-time note, a failure and the good news.
        let access = adw::PreferencesGroup::builder().title(copy::ACCESS).build();
        let switch = adw::SwitchRow::builder().title(copy::ALLOW).build();
        let word = gtk::Label::builder()
            .css_classes(["caption-heading"])
            .valign(gtk::Align::Center)
            // "Available over HTTPS on your home LAN" beside the title is wider than a 360 px window: it is what wraps.
            .wrap(true)
            .wrap_mode(gtk::pango::WrapMode::WordChar)
            .xalign(1.0)
            .justify(gtk::Justification::Right)
            .build();
        switch.add_suffix(&word);
        access.add(&switch);
        let set_password = caption();
        set_password.set_label(copy::SET_PASSWORD);
        let error_group = adw::PreferencesGroup::new();
        let error = Notice::new(Tone::Caution, None);
        error_group.add(&error.root);
        error_group.set_visible(false);
        // Good news is told once and politely; a failure is told at once.
        let notice_group = adw::PreferencesGroup::new();
        let notice = Notice::with_icon("emblem-ok-symbolic", Tone::Positive, None)
            .announcing(gtk::AccessibleAnnouncementPriority::Medium);
        notice_group.add(&notice.root);
        notice_group.set_visible(false);

        // Phone sign-in: the username, and a new password that Go checks.
        let sign_in = adw::PreferencesGroup::builder()
            .title(copy::SIGN_IN)
            .build();
        let username = adw::ActionRow::builder()
            .title(copy::USERNAME)
            .subtitle_selectable(true)
            .build();
        let password = adw::PasswordEntryRow::builder()
            .title(copy::NEW_PASSWORD)
            .build();
        password.accessible_name(copy::NEW_PASSWORD);
        password.update_property(&[gtk::accessible::Property::Description(copy::PASSWORD_NOTE)]);
        sign_in.add(&username);
        sign_in.add(&password);
        let note = caption();
        note.set_label(copy::PASSWORD_NOTE);
        let save = gtk::Button::builder()
            .label(copy::SAVE_ENABLE)
            .css_classes(["suggested-action"])
            .halign(gtk::Align::Start)
            .sensitive(false)
            .build();
        sign_in.add(&note);
        sign_in.add(&save);

        // Connect from your phone: the address, then the four steps.
        let connect = adw::PreferencesGroup::builder()
            .title(copy::CONNECT)
            .build();
        let address_row = adw::ActionRow::builder()
            .title(copy::ADDRESS)
            .subtitle_selectable(true)
            .visible(false)
            .build();
        address_row.set_subtitle_lines(0);
        let copy_address = gtk::Button::builder()
            .icon_name("edit-copy-symbolic")
            .css_classes(["flat", "circular"])
            .valign(gtk::Align::Center)
            .tooltip_text(copy::COPY_ADDRESS)
            .build();
        copy_address.accessible_name(copy::COPY_ADDRESS);
        let open_address = gtk::Button::builder()
            .label(copy::OPEN)
            .valign(gtk::Align::Center)
            .build();
        address_row.add_suffix(&copy_address);
        address_row.add_suffix(&open_address);
        connect.add(&address_row);
        let no_address = caption();
        no_address.set_label(copy::NO_ADDRESS);
        connect.add(&no_address);
        let reveal = gtk::Button::builder()
            .label(copy::SHOW)
            .valign(gtk::Align::Center)
            .visible(false)
            .build();
        let mut steps = Vec::new();
        let steps_group = adw::PreferencesGroup::new();
        for (index, (title, explanation)) in copy::STEPS.into_iter().enumerate() {
            let explanation = if index == 0 {
                copy::FIRST_STEP
            } else {
                explanation
            };
            let row = adw::ActionRow::builder()
                .title(escape(title))
                .subtitle(escape(explanation))
                .build();
            row.set_title_lines(0);
            row.set_subtitle_lines(0);
            let number = gtk::Label::builder()
                .label((index + 1).to_string())
                .css_classes(["caption-heading", style::tone_class(Tone::Neutral).as_str()])
                .accessible_role(gtk::AccessibleRole::Presentation)
                .build();
            row.add_prefix(&number);
            // The step's number is part of its name: the number label draws only.
            let spoken = format!("{}. {title}", index + 1);
            row.accessible_name(&spoken);
            row.update_property(&[gtk::accessible::Property::Description(explanation)]);
            if index == 0 {
                row.add_suffix(&reveal);
            }
            steps_group.add(&row);
            steps.push(Step { row });
        }
        let vpn = caption();
        vpn.set_label(copy::VPN);
        steps_group.add(&vpn);

        // The host firewall, when Go says one will probably block the phone.
        let firewall = adw::PreferencesGroup::builder()
            .title(copy::FIREWALL)
            .visible(false)
            .build();

        page.add(&access);
        page.add(&error_group);
        page.add(&notice_group);
        page.add(&sign_in);
        page.add(&connect);
        page.add(&steps_group);
        page.add(&firewall);
        // The note under the switch goes after its row, with the rest of the group.
        access.add(&set_password);

        let this = Rc::new(Self {
            page,
            switch,
            word,
            set_password,
            error_group,
            error,
            notice_group,
            notice,
            username,
            password,
            save,
            address_row,
            copy_address,
            open_address,
            no_address,
            steps,
            reveal,
            firewall,
            commands: RefCell::default(),
            shown: RefCell::default(),
            busy: Cell::new(Busy::No),
            spoken: RefCell::default(),
            syncing: Cell::new(false),
            told: RefCell::default(),
            hooks,
        });
        let weak = Rc::downgrade(&this);
        this.switch.connect_active_notify(move |row| {
            if let Some(page) = weak.upgrade().filter(|p| !p.syncing.get()) {
                (page.hooks.enable)(row.is_active());
            }
        });
        let weak = Rc::downgrade(&this);
        this.password.connect_changed(move |_| {
            if let Some(page) = weak.upgrade() {
                page.refresh_save();
            }
        });
        let weak = Rc::downgrade(&this);
        this.password.connect_entry_activated(move |_| {
            if let Some(page) = weak.upgrade() {
                page.submit();
            }
        });
        let weak = Rc::downgrade(&this);
        this.save.connect_clicked(move |_| {
            if let Some(page) = weak.upgrade() {
                page.submit();
            }
        });
        let weak = Rc::downgrade(&this);
        this.copy_address.connect_clicked(move |_| {
            if let Some(page) = weak.upgrade()
                && let Some(status) = page.shown.borrow().as_ref()
            {
                (page.hooks.copy)(status.url.clone(), copy::ADDRESS_COPIED);
            }
        });
        let weak = Rc::downgrade(&this);
        this.open_address.connect_clicked(move |_| {
            if let Some(page) = weak.upgrade()
                && let Some(status) = page.shown.borrow().as_ref()
            {
                (page.hooks.open)(status.url.clone());
            }
        });
        let weak = Rc::downgrade(&this);
        this.reveal.connect_clicked(move |_| {
            if let Some(page) = weak.upgrade()
                && let Some(status) = page.shown.borrow().as_ref()
            {
                (page.hooks.reveal)(status.certificate_path.clone());
            }
        });
        // The password is not kept when the page goes away (the Mac's `onDisappear`).
        let weak = Rc::downgrade(&this);
        this.page.connect_unmap(move |_| {
            if let Some(page) = weak.upgrade() {
                page.password.set_text("");
            }
        });
        this
    }

    /// The password is sent only by a press of the button or Enter, and only when there is one and Go is not working.
    fn can_save(&self) -> bool {
        self.busy.get() == Busy::No && !self.password.text().is_empty()
    }

    fn refresh_save(&self) {
        self.save.set_sensitive(self.can_save());
    }

    fn submit(&self) {
        if self.can_save() && (self.hooks.save)(self.password.text().to_string()) {
            self.password.set_text("");
        }
    }

    pub fn update(self: &Rc<Self>, view: &View) {
        self.busy.set(view.busy);
        let status = view.status;
        *self.shown.borrow_mut() = status.cloned();
        let (word, tone) = state_word(view);
        self.word.set_label(word);
        tone_word(&self.word, tone);

        // The switch shows what Go says; it cannot be used while Go works, or before there is a password to enable with.
        self.syncing.set(true);
        self.switch
            .set_active(view.pending.unwrap_or(status.is_some_and(|s| s.enabled)));
        self.syncing.set(false);
        let locked = view.busy != Busy::No || !status.is_some_and(|s| s.configured || s.enabled);
        self.switch.set_activatable(!locked);
        if let Some(toggle) = find_switch(self.switch.upcast_ref()) {
            toggle.set_sensitive(!locked);
        }
        if locked {
            self.switch
                .update_state(&[gtk::accessible::State::Disabled(true)]);
        } else {
            self.switch.reset_state(gtk::AccessibleState::Disabled);
        }
        self.switch.accessible_name(copy::ALLOW);
        self.switch
            .update_property(&[gtk::accessible::Property::Description(word)]);
        *self.spoken.borrow_mut() = (copy::ALLOW.to_string(), word.to_string());
        self.set_password
            .set_visible(!status.is_some_and(|s| s.configured));

        self.error_group.set_visible(view.error.is_some());
        let about = view
            .error_about_password
            .then(|| self.password.clone().upcast::<gtk::Widget>());
        self.error
            .report(view.error, about.as_ref(), view.error_event);
        self.notice_group.set_visible(view.notice.is_some());
        self.notice.report(view.notice, None, view.notice_event);

        self.username
            .set_subtitle(&escape(status.map_or("agent", |s| s.username.as_str())));
        self.save.set_label(if status.is_some_and(|s| s.enabled) {
            copy::UPDATE
        } else {
            copy::SAVE_ENABLE
        });
        self.refresh_save();

        let url = status.map(|s| s.url.as_str()).filter(|u| !u.is_empty());
        self.address_row.set_visible(url.is_some());
        self.no_address.set_visible(url.is_none());
        if let Some(url) = url {
            self.address_row.set_subtitle(&format!(
                "<span font_family=\"monospace\">{}</span>",
                escape(url)
            ));
        }
        self.open_address
            .set_sensitive(status.is_some_and(|s| s.running));
        self.reveal
            .set_visible(status.is_some_and(|s| !s.certificate_path.is_empty()));

        self.show_firewall(status.and_then(|s| s.firewall.as_ref()));
    }

    /// One row per command, rebuilt only when Go's commands change, so a focused copy button keeps its focus through a poll.
    fn show_firewall(self: &Rc<Self>, firewall: Option<&Firewall>) {
        self.firewall.set_visible(firewall.is_some());
        let Some(firewall) = firewall else {
            for row in self.commands.take() {
                self.firewall.remove(&row);
            }
            return;
        };
        self.firewall
            .set_description(Some(&escape(&firewall.message)));
        let same = {
            let rows = self.commands.borrow();
            rows.len() == firewall.commands.len()
                && rows
                    .iter()
                    .zip(&firewall.commands)
                    .all(|(row, command)| row.widget_name() == command.as_str())
        };
        if same {
            return;
        }
        for row in self.commands.take() {
            self.firewall.remove(&row);
        }
        let mut rows = Vec::new();
        for command in &firewall.commands {
            let row = adw::ActionRow::builder()
                .title(format!(
                    "<span font_family=\"monospace\">{}</span>",
                    escape(command)
                ))
                .title_selectable(true)
                .build();
            row.set_title_lines(0);
            row.set_widget_name(command);
            row.accessible_name(command);
            let button = gtk::Button::builder()
                .icon_name("edit-copy-symbolic")
                .css_classes(["flat", "circular"])
                .valign(gtk::Align::Center)
                .tooltip_text(copy::COPY_COMMAND)
                .build();
            button.accessible_name(copy::COPY_COMMAND);
            // Each button is told apart by the command it copies.
            button.update_property(&[gtk::accessible::Property::Description(command)]);
            let (weak, text) = (Rc::downgrade(self), command.clone());
            button.connect_clicked(move |_| {
                if let Some(page) = weak.upgrade() {
                    (page.hooks.copy)(text.clone(), copy::COMMAND_COPIED);
                }
            });
            row.add_suffix(&button);
            self.firewall.add(&row);
            rows.push(row);
        }
        *self.commands.borrow_mut() = rows;
    }

    /// A change was asked for while Go is still working on one. The switch cannot be used meanwhile, so this is only a programmatic
    /// or assistive-technology activation: the page says what it is doing instead of ignoring it.
    pub fn refuse_while_busy(&self) {
        self.told.borrow_mut().push(copy::APPLYING.to_string());
        if let Some(window) = self
            .page
            .root()
            .and_then(|root| root.dynamic_cast::<gtk::Widget>().ok())
        {
            announce(
                &window,
                copy::APPLYING,
                gtk::AccessibleAnnouncementPriority::Medium,
            );
        }
    }

    /// What was said of refused changes, for the tests.
    #[doc(hidden)]
    pub fn told(&self) -> Vec<String> {
        self.told.borrow().clone()
    }

    /// The labels the page shows, in order, hidden ones left out, for the tests.
    #[doc(hidden)]
    pub fn shown_text(&self) -> Vec<String> {
        fn visit(widget: &gtk::Widget, out: &mut Vec<String>) {
            if !widget.is_visible() {
                return;
            }
            if let Some(label) = widget.downcast_ref::<gtk::Label>() {
                // What is drawn, not the markup it was set from.
                if !label.text().is_empty() {
                    out.push(label.text().to_string());
                }
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                visit(&c, out);
                child = c.next_sibling();
            }
        }
        let mut out = Vec::new();
        visit(self.page.upcast_ref(), &mut out);
        out
    }

    #[doc(hidden)]
    pub fn switch_row(&self) -> &adw::SwitchRow {
        &self.switch
    }

    #[doc(hidden)]
    pub fn toggle(&self) -> Option<gtk::Switch> {
        find_switch(self.switch.upcast_ref())
    }

    #[doc(hidden)]
    pub fn word_label(&self) -> &gtk::Label {
        &self.word
    }

    /// The name and the description last set on the switch row, for the tests.
    #[doc(hidden)]
    pub fn spoken(&self) -> (String, String) {
        self.spoken.borrow().clone()
    }

    #[doc(hidden)]
    pub fn password_row(&self) -> &adw::PasswordEntryRow {
        &self.password
    }

    #[doc(hidden)]
    pub fn save_button(&self) -> &gtk::Button {
        &self.save
    }

    #[doc(hidden)]
    pub fn copy_address_button(&self) -> &gtk::Button {
        &self.copy_address
    }

    #[doc(hidden)]
    pub fn open_button(&self) -> &gtk::Button {
        &self.open_address
    }

    #[doc(hidden)]
    pub fn reveal_button(&self) -> &gtk::Button {
        &self.reveal
    }

    #[doc(hidden)]
    pub fn address_row(&self) -> &adw::ActionRow {
        &self.address_row
    }

    #[doc(hidden)]
    pub fn username_row(&self) -> &adw::ActionRow {
        &self.username
    }

    /// The four steps' rows, for the tests.
    #[doc(hidden)]
    pub fn step_rows(&self) -> Vec<adw::ActionRow> {
        self.steps.iter().map(|s| s.row.clone()).collect()
    }

    /// The firewall commands' rows and their copy buttons, in Go's order, for the tests.
    #[doc(hidden)]
    pub fn command_rows(&self) -> Vec<(String, gtk::Button)> {
        fn button(widget: &gtk::Widget) -> Option<gtk::Button> {
            if let Some(b) = widget.downcast_ref::<gtk::Button>() {
                return Some(b.clone());
            }
            let mut child = widget.first_child();
            while let Some(c) = child {
                if let Some(found) = button(&c) {
                    return Some(found);
                }
                child = c.next_sibling();
            }
            None
        }
        self.commands
            .borrow()
            .iter()
            .filter_map(|row| Some((row.widget_name().to_string(), button(row.upcast_ref())?)))
            .collect()
    }

    #[doc(hidden)]
    pub fn firewall_group(&self) -> &adw::PreferencesGroup {
        &self.firewall
    }

    /// The sentences announced to assistive technology so far (failures, then good news), for the tests.
    #[doc(hidden)]
    pub fn announced(&self) -> (Vec<String>, Vec<String>) {
        (self.error.announced(), self.notice.announced())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const READY: &str = include_str!("../../native/tests/fixtures/remote-status-ready-linux.json");
    const OFF: &str = include_str!("../../native/tests/fixtures/remote-status-off-linux.json");
    const SAVED: &str = include_str!("../../native/tests/fixtures/remote-status-saved-linux.json");
    const ATTENTION: &str =
        include_str!("../../native/tests/fixtures/remote-status-attention-linux.json");

    fn edited(from: &str, to: &str) -> Vec<u8> {
        READY.replace(from, to).into_bytes()
    }

    #[test]
    fn go_answers_parse_and_say_what_they_are() {
        let ready = parse(READY.as_bytes()).unwrap();
        assert!(ready.enabled && ready.running && ready.configured);
        assert_eq!(ready.url, "https://192.168.1.20:8443/");
        assert_eq!(ready.firewall.as_ref().unwrap().commands.len(), 2);
        let off = parse(OFF.as_bytes()).unwrap();
        assert!(!off.configured && off.url.is_empty() && off.certificate_path.is_empty());
        assert!(parse(SAVED.as_bytes()).is_ok());
        let attention = parse(ATTENTION.as_bytes()).unwrap();
        assert_eq!(
            attention.error.as_deref(),
            Some("Remote service is not running")
        );
    }

    #[test]
    fn a_field_out_of_place_or_an_answer_that_cannot_be_true_is_refused() {
        // A field Go adds, drops or retypes is a contract error.
        assert!(
            parse(&edited(
                "\"running\": true,",
                "\"running\": true, \"extra\": 1,"
            ))
            .is_err()
        );
        assert!(parse(&edited("\"firewall\"", "\"fire\"")).is_err());
        assert!(parse(&edited("\"running\": true", "\"running\": \"yes\"")).is_err());
        assert!(
            parse(&edited(
                "\"max_peers\": 1024",
                "\"max_peers\": 1024, \"x\": 0"
            ))
            .is_err()
        );
        assert!(parse(b"not json").is_err() && parse(b"{}").is_err());
        // Serving while off, on with no password, an address before setup, and an address that is not this service's.
        assert!(parse(&edited("\"enabled\": true", "\"enabled\": false")).is_err());
        assert!(parse(&edited("\"configured\": true", "\"configured\": false")).is_err());
        assert!(
            parse(
                OFF.replace("\"url\": \"\"", "\"url\": \"https://a:8743/\"")
                    .as_bytes()
            )
            .is_err()
        );
        for url in [
            "http://192.168.1.20:8443/",
            "https://192.168.1.20:9999/",
            "https://192.168.1.20:8443/x/",
            "https://192.168.1.20:8443/ ",
            "https://user@192.168.1.20:8443/",
            "https://192.168.1.20:8443/?q=:8443/",
            "https://192.168.1.20:8443/#x",
            "https:///:8443/",
            "",
        ] {
            let bad = READY.replace("https://192.168.1.20:8443/", url);
            assert!(parse(bad.as_bytes()).is_err(), "accepted {url:?}");
        }
        assert!(parse(&edited("\"port\": 8443", "\"port\": 80")).is_err());
        assert!(
            parse(&edited("/srv/queue-account/", "srv/queue-account/")).is_err(),
            "a certificate path is absolute"
        );
        assert!(parse(&edited("\"commands\": [", "\"commands\": [],\"x\": [")).is_err());
        let empty = READY.replace("\"sudo ufw allow 8443/tcp\"", "\"\"");
        assert!(parse(empty.as_bytes()).is_err(), "an empty command");
    }

    #[test]
    fn the_password_goes_as_json_and_never_as_text_in_a_failure() {
        let input = configuration("pa\"ss\\wörd");
        assert_eq!(
            serde_json::from_slice::<serde_json::Value>(&input).unwrap(),
            serde_json::json!({"password": "pa\"ss\\wörd"})
        );
        assert_eq!(
            redact("Cannot use hunter2 here", "hunter2"),
            "Cannot use [redacted] here"
        );
        assert_eq!(redact("nothing", ""), "nothing");
        // A part of the password, a run of four or more characters, goes too: a controller that echoes it cut off, or in pieces.
        assert_eq!(
            redact("echo: correct hor", "correct horse"),
            "echo: [redacted]"
        );
        assert_eq!(redact("x hors y", "correct horse"), "x[redacted] y");
        assert_eq!(
            redact("ho rse", "correct horse"),
            "ho rse",
            "three characters are not a run"
        );
        // Short passwords are replaced whole.
        assert_eq!(redact("is abc ok", "abc"), "is [redacted] ok");
        assert_eq!(
            password_in(br#"{"password":"pa ss"}"#).as_deref(),
            Some("pa ss")
        );
        assert!(password_in(b"not json").is_none());
        // Text shorter than the run, and an empty text, are no trouble.
        assert_eq!(redact("ab", "correct horse"), "ab");
        assert_eq!(redact("", "abc"), "");
        // Characters, not bytes: a multi-byte password is found and nothing is cut inside a character.
        assert_eq!(redact("ça va: pässwörd!", "pässwörd"), "ça va: [redacted]!");
    }

    /// A password the size of a paste against a large output is one pass: the work was once cubic in the password, and an hour of
    /// a frozen window for a paste of 16 KB. This bound is a hang guard, not a timing claim.
    #[test]
    fn a_huge_password_is_redacted_in_one_pass() {
        let mut seed = 12345_u64;
        let mut letter = || {
            seed = seed
                .wrapping_mul(6364136223846793005)
                .wrapping_add(1442695040888963407);
            char::from(b'a' + ((seed >> 33) % 26) as u8)
        };
        let password: String = (0..65_536).map(|_| letter()).collect();
        let text = format!(
            "{}{}{}",
            "#".repeat(500_000),
            &password[60_000..60_400],
            "~".repeat(500_000)
        );
        let started = std::time::Instant::now();
        let out = redact(&text, &password);
        assert!(
            started.elapsed() < std::time::Duration::from_secs(10),
            "{:?}",
            started.elapsed()
        );
        assert!(
            out.len() < text.len()
                && out.contains("[redacted]")
                && !out.contains(&password[60_000..60_010])
        );
        // And a long password against an output that has none of it changes nothing.
        let plain = "#".repeat(1_000_000);
        assert_eq!(redact(&plain, &password), plain);
    }

    fn view<'a>(status: Option<&'a Status>, busy: Busy, error: Option<&'a str>) -> View<'a> {
        View {
            status,
            busy,
            error,
            notice: None,
            pending: None,
            error_about_password: false,
            error_event: 0,
            notice_event: 0,
        }
    }

    #[test]
    fn the_state_word_is_the_macs_in_the_macs_order() {
        let ready = parse(READY.as_bytes()).unwrap();
        let off = parse(OFF.as_bytes()).unwrap();
        let waiting = Status {
            running: false,
            error: None,
            ..ready.clone()
        };
        let word = |status: Option<&Status>, busy, error| state_word(&view(status, busy, error));
        assert_eq!(
            word(None, Busy::Reading, None),
            (copy::LOADING, Tone::Neutral)
        );
        assert_eq!(
            word(None, Busy::No, None),
            (copy::UNAVAILABLE, Tone::Neutral)
        );
        assert_eq!(word(Some(&off), Busy::No, None), (copy::OFF, Tone::Neutral));
        assert_eq!(
            word(Some(&ready), Busy::No, None),
            (copy::RUNNING, Tone::Positive)
        );
        assert_eq!(
            word(Some(&waiting), Busy::No, None),
            (copy::WAITING, Tone::Caution)
        );
        // Applying wins over the state, and a failure wins over both.
        assert_eq!(
            word(Some(&ready), Busy::Changing, None),
            (copy::APPLYING, Tone::Positive)
        );
        assert_eq!(
            word(Some(&ready), Busy::Changing, Some("x")),
            (copy::ATTENTION, Tone::Caution)
        );
        // A poll in the background changes no word.
        assert_eq!(
            word(Some(&ready), Busy::Reading, None),
            (copy::RUNNING, Tone::Positive)
        );
    }

    #[test]
    fn the_status_error_wins_and_hides_the_good_news_and_each_change_is_a_new_event() {
        let mut state = State {
            status: Some(parse(ATTENTION.as_bytes()).unwrap()),
            error: Some("a controller failure".into()),
            notice: Some(copy::ENABLED.into()),
            ..State::default()
        };
        assert_eq!(
            state.effective_error(),
            Some("Remote service is not running")
        );
        assert!(
            state.view().notice.is_none(),
            "no good news while something needs attention"
        );
        state.settle_events();
        let first = state.error_event;
        state.settle_events();
        assert_eq!(
            state.error_event, first,
            "the same sentence is not told again"
        );
        state.status = Some(parse(READY.as_bytes()).unwrap());
        state.error = None;
        state.settle_events();
        assert_eq!(state.view().notice, Some(copy::ENABLED));
        assert!(state.notice_event > 0 && state.error_event > first);
        // The same failure after the line was cleared is a new event.
        state.error = Some("again".into());
        state.settle_events();
        let told = state.error_event;
        state.error = None;
        state.settle_events();
        state.error = Some("again".into());
        state.settle_events();
        assert!(state.error_event > told + 1);
    }

    #[test]
    fn the_steps_are_the_macs_and_the_first_is_this_platforms() {
        assert!(
            copy::STEPS[0]
                .1
                .contains("Share certificate or Show in Finder")
        );
        assert!(!copy::FIRST_STEP.contains("AirDrop") && !copy::FIRST_STEP.contains("Finder"));
        assert!(copy::FIRST_STEP.contains(copy::SHOW));
        for (title, explanation) in copy::STEPS {
            assert!(!title.contains("Mac") && !explanation.contains("macOS"));
        }
    }
}
