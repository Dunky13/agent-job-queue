//! Style: the generated token CSS and the accent policy.
//! Colors come from `data/tokens.css`, which `queue-tool tokens` writes. The app sets no accent:
//! libadwaita 1.6 and later apply the system accent themselves, and 1.5 has none, so a build
//! against the minimum shows the default accent. Window, surface and control colors stay the
//! platform's own, and in a high-contrast setting the token rules are switched off.

use crate::model::Tone;
use adw::prelude::*;
use gtk::gdk;

const TOKENS: &str = include_str!("../data/tokens.css");

/// The Queue page's own rules, in the window's and libadwaita's colors only: no hex value and no token color, so the
/// platform's palette and high contrast apply. Tone colors come from the token classes.
const CHROME: &str = "
.aq-tag { padding: 1px 7px; border-radius: 999px; background-color: alpha(currentColor, 0.1); }
.aq-tag-accent { background-color: alpha(@accent_bg_color, 0.3); color: @window_fg_color; }
.aq-job-row.aq-selected { background-color: alpha(@accent_bg_color, 0.15); }
";

/// Loads the token CSS for the display. Call once, after GTK is initialized.
pub fn install() {
    let Some(display) = gdk::Display::default() else {
        return;
    };
    crate::icons::install(&display);
    let provider = gtk::CssProvider::new();
    provider.load_from_string(TOKENS);
    gtk::style_context_add_provider_for_display(
        &display,
        &provider,
        gtk::STYLE_PROVIDER_PRIORITY_APPLICATION,
    );
    let chrome = gtk::CssProvider::new();
    chrome.load_from_string(CHROME);
    gtk::style_context_add_provider_for_display(
        &display,
        &chrome,
        gtk::STYLE_PROVIDER_PRIORITY_APPLICATION,
    );
}

/// Keeps `aq-light` or `aq-dark` on the window in step with AdwStyleManager, and neither in a
/// high-contrast setting, where libadwaita's own colors replace the tokens.
pub fn follow_appearance(window: &impl IsA<gtk::Widget>) {
    let manager = adw::StyleManager::default();
    let widget = window.as_ref().clone();
    let apply = move |manager: &adw::StyleManager| {
        widget.remove_css_class("aq-light");
        widget.remove_css_class("aq-dark");
        if !manager.is_high_contrast() {
            widget.add_css_class(if manager.is_dark() {
                "aq-dark"
            } else {
                "aq-light"
            });
        }
    };
    apply(&manager);
    manager.connect_dark_notify(apply.clone());
    manager.connect_high_contrast_notify(apply);
}

/// The CSS class for a Go tone ("neutral", "positive", "caution", "critical").
pub fn tone_class(tone: Tone) -> String {
    format!("aq-tone-{}", tone.name())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tokens_define_no_accent_and_no_hex_in_rules() {
        assert!(!TOKENS.contains("accent_"), "the app never sets an accent");
        assert!(!CHROME.contains('#'), "the chrome rules name no hex value");
        for rule in TOKENS.lines().filter(|line| line.starts_with('.')) {
            assert!(
                !rule.contains('#'),
                "rules use the named token colors: {rule}"
            );
        }
    }
}
