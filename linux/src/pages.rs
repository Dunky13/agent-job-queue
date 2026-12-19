//! The nine pages, in the order and with the names the sidebar shows on every platform
//! (spec section 1; `AppDestination` in `native/Shell/WindowCoordinator.swift`). Subtitles use the
//! Linux words: "this computer" for "this Mac", and no mention of macOS.

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Page {
    Queue,
    Learning,
    System,
    General,
    Scheduling,
    Agents,
    PhoneAccess,
    Updates,
    Permissions,
}

/// The heading row before the Settings pages.
pub const SETTINGS_HEADING: &str = "Settings";

impl Page {
    pub const SECTIONS: [Page; 3] = [Page::Queue, Page::Learning, Page::System];
    pub const SETTINGS: [Page; 6] = [
        Page::General,
        Page::Scheduling,
        Page::Agents,
        Page::PhoneAccess,
        Page::Updates,
        Page::Permissions,
    ];

    pub fn all() -> impl Iterator<Item = Page> {
        Self::SECTIONS.into_iter().chain(Self::SETTINGS)
    }

    pub fn title(self) -> &'static str {
        match self {
            Page::Queue => "Queue",
            Page::Learning => "Learning",
            Page::System => "System",
            Page::General => "General",
            Page::Scheduling => "Scheduling",
            Page::Agents => "Agents",
            Page::PhoneAccess => "Phone access",
            Page::Updates => "About and updates",
            Page::Permissions => "Permissions",
        }
    }

    pub fn subtitle(self) -> &'static str {
        match self {
            Page::Queue => "",
            Page::Learning => "Measured costs, and how future jobs share them.",
            Page::System => "This computer's memory and CPU as the scheduler sees them.",
            Page::General => "How Agent Queue starts.",
            Page::Scheduling => "How many jobs run, and how much of the computer stays free.",
            Page::Agents => "Help your coding agents share the heavy-command queue.",
            Page::PhoneAccess => {
                "Open the queue from your phone over your home network or existing VPN."
            }
            Page::Updates => "The running version and its updates.",
            Page::Permissions => "What this app may ask about, and why.",
        }
    }

    /// Shown on a page that has no content yet or does not apply here.
    pub fn placeholder(self) -> &'static str {
        match self {
            Page::Permissions => {
                "The Linux desktop asks for no permissions on this app's behalf, so there is nothing to grant here."
            }
            Page::Updates => {
                "Updates come from your package manager. This page shows the version and tells you when a newer one is available."
            }
            _ => "This page arrives in a later release.",
        }
    }

    pub fn icon(self) -> &'static str {
        match self {
            Page::Queue => "view-list-symbolic",
            Page::Learning => "document-properties-symbolic",
            Page::System => "utilities-system-monitor-symbolic",
            Page::General => "preferences-system-symbolic",
            Page::Scheduling => "preferences-system-time-symbolic",
            Page::Agents => "utilities-terminal-symbolic",
            Page::PhoneAccess => "phone-symbolic",
            Page::Updates => "help-about-symbolic",
            Page::Permissions => "security-high-symbolic",
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn nine_pages_in_the_shared_order() {
        let titles: Vec<_> = Page::all().map(Page::title).collect();
        assert_eq!(
            titles,
            [
                "Queue",
                "Learning",
                "System",
                "General",
                "Scheduling",
                "Agents",
                "Phone access",
                "About and updates",
                "Permissions"
            ]
        );
    }

    #[test]
    fn linux_words_never_name_the_mac() {
        for page in Page::all() {
            for text in [page.subtitle(), page.placeholder()] {
                assert!(!text.contains("Mac") && !text.contains("macOS"), "{text}");
            }
        }
    }
}
