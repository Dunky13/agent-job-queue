//! What every inspector that overlays its page needs (spec section 2, Inspector): the Queue's job detail and Learning's group
//! share it, so a fix for libadwaita 1.5 and 1.6 reaches both.

use adw::prelude::*;

/// While the pane overlays the page, the page behind it takes no focus, so Tab and a screen reader cannot enter it. libadwaita
/// makes it so itself from 1.7 (adw-overlay-split-view.c, `set_show_sidebar` and `set_collapsed`:
/// `gtk_widget_set_can_focus (content_bin, !collapsed || !show_sidebar)`); 1.5 and 1.6 do not, so the window does the same on
/// the page it gives the split view. `can-focus` false keeps focus from the widget and all its descendants.
pub fn sync_inert(split: &adw::OverlaySplitView, content: &impl IsA<gtk::Widget>) {
    content.set_can_focus(!(split.is_collapsed() && split.shows_sidebar()));
}

/// A pane that is not shown takes no focus either. libadwaita 1.5 (GNOME 46, Ubuntu 24.04) keeps a closed pane in the focus chain:
/// Tab went from the page into six controls of the closed job detail (Done, Refresh, Open log, its output...) with nothing on the
/// screen to show where focus was. `can-focus` false on the pane keeps focus from it and all its descendants, and the pane is open
/// again, and focusable, before the window moves focus into it.
pub fn sync_pane_inert(split: &adw::OverlaySplitView) {
    if let Some(pane) = split.sidebar() {
        pane.set_can_focus(split.shows_sidebar());
    }
}

/// Opens or closes the pane. Opening makes it focusable first: libadwaita 1.7 and later move focus into a pane as it opens, before
/// the notification `keep_pane_inert` answers, and a pane that still refused focus then would leave it where it was.
pub fn set_pane_shown(split: &adw::OverlaySplitView, shown: bool) {
    if shown && let Some(pane) = split.sidebar() {
        pane.set_can_focus(true);
    }
    split.set_show_sidebar(shown);
}

/// `sync_pane_inert` now and whenever the pane opens or closes, or is replaced.
pub fn keep_pane_inert(split: &adw::OverlaySplitView) {
    sync_pane_inert(split);
    for property in ["show-sidebar", "sidebar"] {
        split.connect_notify_local(Some(property), |split, _| sync_pane_inert(split));
    }
}

/// `sync_inert` now and after every change of what it depends on.
pub fn keep_inert(
    split: &adw::OverlaySplitView,
    content: &(impl IsA<gtk::Widget> + Clone + 'static),
) {
    sync_inert(split, content);
    for property in ["show-sidebar", "collapsed"] {
        let content = content.clone();
        split.connect_notify_local(Some(property), move |split, _| sync_inert(split, &content));
    }
}

/// libadwaita hides the overlay itself when the dimmed page behind it is clicked (adw-overlay-split-view.c, `released_cb` calls
/// `set_show_sidebar (FALSE)`), whatever `enable_hide_gesture` says. `close` is the window's own way of closing the pane, so the
/// selection, the focus and the highlighted row follow, as they do for Done and Escape. `wanted` says whether a hide is the
/// person's (not one the window makes itself while it closes or changes pages).
pub fn on_hidden_by_the_page(
    split: &adw::OverlaySplitView,
    wanted: impl Fn() -> bool + 'static,
    close: impl Fn() + 'static,
) {
    split.connect_show_sidebar_notify(move |split| {
        if !split.shows_sidebar() && wanted() {
            close();
        }
    });
}
