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
.aq-selection-bar { background-color: alpha(@accent_bg_color, 0.08); border-radius: 6px; padding: 6px 8px; }
.aq-pane-head { padding: 18px 18px 0 18px; }
.aq-pane-notice { padding: 8px 18px 0 18px; }
.aq-pane-body { padding: 12px 18px 18px 18px; }
.aq-tag-significant { font-weight: 700; }
.aq-tag-accent { background-color: alpha(@accent_bg_color, 0.3); color: @window_fg_color; }
.aq-job-row.aq-selected, .aq-group-row.aq-selected { background-color: alpha(@accent_bg_color, 0.15); }
.aq-meter progressbar > trough, .aq-bar progressbar > trough { min-height: 10px; min-width: 40px; }
.aq-meter progressbar > trough > progress, .aq-bar progressbar > trough > progress { min-height: 10px; background-image: none; }
.aq-meter progressbar.aq-meter-all > trough { background-color: alpha(@window_fg_color, 0.12); }
/* The progress node sets its own text color (the accent's foreground), so currentColor there is nearly the track's own light: the window's foreground is what reads in both appearances. */
.aq-meter progressbar.aq-meter-all > trough > progress { background-color: alpha(@window_fg_color, 0.45); }
.aq-meter progressbar.aq-meter-queue > trough, .aq-meter progressbar.aq-meter-mark > trough { background: none; box-shadow: none; }
.aq-meter progressbar.aq-meter-queue > trough > progress { background-color: @accent_bg_color; border-top-right-radius: 0; border-bottom-right-radius: 0; }
.aq-meter progressbar.aq-meter-mark > trough > progress { background-color: transparent; border-radius: 0; border-right: 2px solid @window_fg_color; }
/* Under a tone the fill is that tone's token (below); in high contrast the window drops its light and dark classes, so the fill is the window's foreground. It was currentColor, which on a progress node is the accent's foreground: white on a white track, a Memory bar with nothing in it. */
.aq-bar progressbar > trough > progress { background-color: @window_fg_color; }
.aq-bar-accent progressbar > trough > progress { background-color: @accent_bg_color; }
.aq-dot { min-width: 7px; min-height: 7px; border-radius: 999px; background-color: currentColor; }
";

/// The chrome rules, and the bars' tone fills: a progress node sets its own text color, so the tone cannot come by inheritance and
/// is spelled with the token colors by name.
fn chrome_css() -> String {
    let mut css = CHROME.to_string();
    for (appearance, suffix) in [("light", "light"), ("dark", "dark")] {
        for (tone, token) in [
            (Tone::Neutral, "secondary_text"),
            (Tone::Positive, "positive"),
            (Tone::Caution, "caution"),
            (Tone::Critical, "critical"),
        ] {
            css.push_str(&format!(
                ".aq-{appearance} .aq-bar progressbar.{} > trough > progress {{ background-color: @aq_{token}_{suffix}; }}\n",
                tone_class(tone)
            ));
        }
    }
    css
}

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
    chrome.load_from_string(&chrome_css());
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

/// The text size the desktop asks for, as libadwaita's `sp` unit reads it: `gtk-xft-dpi` against 96 dpi, and never under 1.
pub fn text_scale() -> f64 {
    gtk::Settings::default().map_or(1.0, |settings| {
        (f64::from(settings.gtk_xft_dpi()) / 1024.0 / 96.0).max(1.0)
    })
}

/// A width of `px` pixels at the default text size, as many pixels as it takes at this one. A window's least width is stated
/// in pixels (libadwaita: 360, so it fits a phone), but what has to fit in it is text, so at a text scale of 2 the same layout
/// needs twice the pixels; a declared minimum that stayed put let the page run on past the window's edge.
pub fn scaled(px: i32) -> i32 {
    (f64::from(px) * text_scale()).ceil() as i32
}

/// Calls `apply` on the widget now and whenever the desktop changes the text size, for as long as the widget lives: the handler holds
/// it weakly and lets go of the settings at the first change after it is gone.
pub fn follow_text_scale<W: IsA<gtk::Widget>>(widget: &W, apply: impl Fn(&W) + 'static) {
    apply(widget);
    let Some(settings) = gtk::Settings::default() else {
        return;
    };
    let weak = widget.downgrade();
    let connected = std::rc::Rc::new(std::cell::RefCell::new(None));
    let handler = {
        let (connected, settings) = (connected.clone(), settings.downgrade());
        move |_: &gtk::Settings| match weak.upgrade() {
            Some(widget) => apply(&widget),
            None => {
                if let (Some(settings), Some(id)) =
                    (settings.upgrade(), connected.borrow_mut().take())
                {
                    settings.disconnect(id);
                }
            }
        }
    };
    *connected.borrow_mut() = Some(settings.connect_gtk_xft_dpi_notify(handler));
}

/// Gives a widget the class of one Go tone and none of the others.
pub fn set_tone(widget: &impl IsA<gtk::Widget>, tone: Tone) {
    for other in [Tone::Neutral, Tone::Positive, Tone::Caution, Tone::Critical] {
        widget.remove_css_class(&tone_class(other));
    }
    widget.add_css_class(&tone_class(tone));
}

/// The CSS class for a Go tone ("neutral", "positive", "caution", "critical").
pub fn tone_class(tone: Tone) -> String {
    format!("aq-tone-{}", tone.name())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// In high contrast the window has neither `aq-light` nor `aq-dark`, so the bars' default fill is all there is, and it must be
    /// a color the window has: `currentColor` on a progress node is the accent's foreground (white), which left the Queue page's
    /// Memory bar empty on libadwaita 1.5 and 1.10 (seen in a real GNOME session with the contrast setting on).
    #[test]
    fn a_tone_bar_has_a_visible_fill_when_the_tones_are_off() {
        let default_fill = CHROME
            .lines()
            .find(|line| line.starts_with(".aq-bar progressbar > trough > progress {"))
            .expect("the bars' default rule");
        assert!(
            default_fill.contains("@window_fg_color") && !default_fill.contains("currentColor"),
            "{default_fill}"
        );
    }

    #[test]
    fn tokens_define_no_accent_and_no_hex_in_rules() {
        assert!(!TOKENS.contains("accent_"), "the app never sets an accent");
        assert!(!CHROME.contains('#'), "the chrome rules name no hex value");
        assert!(
            !chrome_css().contains('#'),
            "nor do the generated bar rules"
        );
        for rule in TOKENS.lines().filter(|line| line.starts_with('.')) {
            assert!(
                !rule.contains('#'),
                "rules use the named token colors: {rule}"
            );
        }
    }
}
