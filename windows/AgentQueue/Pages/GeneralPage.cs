using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;

namespace AgentQueue.Pages;

/// <summary>
/// Settings > General: whether the app opens when the person signs in, the Mac's Login group (<c>GeneralSettings</c> in <c>QueueSettings.swift</c>)
/// in Windows' words ("sign in"). The switch is the per-user Run value (ADR 0015) and the page shows what the registry says each time it is read
/// (when the page opens, on Refresh and when the window becomes active again), never a remembered choice: an entry another tool changed, one the user
/// turned off in Startup apps, or one that starts something else shows as it is. The switch is off and cannot be used while Windows keeps the entry off,
/// and the page says so and offers to open Startup apps, because that is the user's choice, not this switch's to undo.
/// </summary>
internal sealed partial class GeneralPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "general");

    private readonly LoginItem login;
    private readonly IDesktop desktop;
    private readonly Button refresh;
    private readonly Card card = new(LoginWords.SignIn(LoginWords.Title));
    private readonly ToggleSwitch toggle = Ui.Named(new ToggleSwitch { OnContent = "", OffContent = "", HorizontalAlignment = HorizontalAlignment.Right, MinWidth = 0 }, LoginWords.SignIn(LoginWords.Switch));
    private readonly TextBlock stateText = Ui.Secondary("", caption: false);
    private readonly Button startupApps = Ui.Named(new Button { Content = LoginWords.OpenStartupApps }, LoginWords.OpenStartupApps);
    private readonly NoticeLine error = new();

    private LoginState? state;
    private string? unreadable;
    private bool reading, changing, updating;
    // A read asked for while another read or a change was in flight is remembered and run when that is over, so it is never lost with a read that is dropped.
    private bool readAgain, readAgainExplicit;
    private string? shownFailure;
    // The state a change reported as its outcome ("turned off in Startup apps"); the sentence goes when a read finds the state is no longer that.
    private LoginKind? failureAbout;
    // Counts the starts and ends of changes: a read that began before a change ended may carry the registry from before it, and is dropped.
    private int generation;

    public GeneralPage(LoginItem login, IDesktop desktop)
    {
        this.login = login;
        this.desktop = desktop;
        refresh = Ui.Named(new Button { Content = "Refresh" }, "Refresh");
        refresh.Click += (_, _) => Fault.Run(() => ReadAsync());

        var row = new Grid { ColumnSpacing = Ui.Space(3) };
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var label = Ui.Text(LoginWords.SignIn(LoginWords.Switch));
        label.VerticalAlignment = VerticalAlignment.Center;
        // The switch carries the name; the label beside it is not read a second time.
        AutomationProperties.SetAccessibilityView(label, AccessibilityView.Raw);
        row.Children.Add(label);
        Grid.SetColumn(toggle, 1);
        row.Children.Add(toggle);
        startupApps.HorizontalAlignment = HorizontalAlignment.Left;
        startupApps.Click += (_, _) => OpenStartupApps();
        toggle.Toggled += (_, _) =>
        {
            if (updating) return;
            var wanted = toggle.IsOn;
            Fault.Run(() => ChangeAsync(wanted));
        };
        // The Mac's card has no line under its title; the card is as wide as the Scheduling cards, so the switch sits at the same edge.
        card.Subtitle.Visibility = Visibility.Collapsed;
        card.Root.MinWidth = 480;
        card.Body.Children.Add(row);
        card.Body.Children.Add(stateText);
        card.Body.Children.Add(startupApps);
        card.Body.Children.Add(Ui.Secondary(LoginWords.SignIn(LoginWords.Caption)));

        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), card.Root, error }) body.Children.Add(item);
        Content = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        Show();
        Loaded += (_, _) => Fault.Run(() => ReadAsync());
    }

    /// <summary>The window came back to the front: another tool may have changed the entry meanwhile. Nothing the person did, so nothing is announced again.</summary>
    internal void Reactivated()
    {
        if (IsLoaded) Fault.Run(() => ReadAsync(explicitRead: false));
    }

    // Reads the registry off the UI thread; a read that cannot be made says why, and the switch cannot be used. The person's own read (opening the
    // page, Refresh) clears a change failure and announces what it finds; one the window's coming back made keeps a failure the person may not have
    // read yet and says nothing it has said already.
    internal async Task ReadAsync(bool explicitRead = true)
    {
        if (reading || changing)
        {
            readAgain = true;
            readAgainExplicit |= explicitRead;
            return;
        }
        reading = true;
        var began = generation;
        LoginState? read = null;
        string? problem = null;
        try
        {
            read = await Task.Run(login.Read);
        }
        catch (LoginItemException failure)
        {
            problem = failure.Message;
        }
        finally
        {
            reading = false;
        }
        // A change that ran meanwhile read the registry itself, after its write; this older answer must not replace it.
        if (began == generation)
        {
            state = read;
            var sentence = problem is null ? null : LoginWords.UnreadableBecause(problem);
            var changed = sentence != unreadable;
            unreadable = sentence;
            if (explicitRead || (failureAbout is { } about && read?.Kind != about)) ClearError();
            ApplyMark();
            Show();
            if (sentence is not null && (explicitRead || changed)) Announce.Say(stateText, sentence, refusal: true);
        }
        RunPendingRead();
#if TEST_HOOKS
        firstRead.TrySetResult();
#endif
    }

    private void RunPendingRead()
    {
        if (!readAgain || reading || changing) return;
        var explicitRead = readAgainExplicit;
        readAgain = readAgainExplicit = false;
        Fault.Run(() => ReadAsync(explicitRead));
    }

    private async Task ChangeAsync(bool wanted)
    {
        // One change at a time: a second press while the first is written is put back, and the switch keeps the keyboard it has.
        if (changing || state is not { CanChange: true })
        {
            Show();
            return;
        }
        changing = true;
        generation++;
        ClearError();
        string? failure = null;
        try
        {
            await Task.Run(() =>
            {
                if (wanted) login.Enable();
                else login.Disable();
            });
        }
        catch (LoginItemException problem)
        {
            failure = LoginWords.ChangeFailure(problem.Message);
        }
        try
        {
            // What the registry says now is what is shown, whatever was asked: the user's Startup apps choice can keep the entry off.
            state = await Task.Run(login.Read);
            unreadable = null;
        }
        catch (LoginItemException problem)
        {
            state = null;
            unreadable = LoginWords.UnreadableBecause(problem.Message);
        }
        finally
        {
            changing = false;
            generation++;
        }
        // Asked on, and the entry reads back as not on: Startup apps (or another tool) is keeping it off, and that is said as the outcome.
        var outcome = failure is null && unreadable is null && wanted && state?.Kind != LoginKind.Enabled;
        if (outcome) failure = LoginWords.For(state);
        ApplyMark();
        Show();
        if (failure is not null) Fail(failure, outcome ? state?.Kind : null);
        else if (unreadable is not null) Announce.Say(stateText, unreadable, refusal: true);
        RunPendingRead();
#if TEST_HOOKS
        changeDone?.TrySetResult();
#endif
    }

    private void OpenStartupApps()
    {
        try
        {
            desktop.OpenStartupApps();
        }
        catch (Exception problem) when (problem is System.ComponentModel.Win32Exception or InvalidOperationException)
        {
            Fail(problem.Message);
        }
    }

    private void Show()
    {
        var focused = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);
        startupApps.Visibility = state?.Kind == LoginKind.TurnedOffInStartupApps ? Visibility.Visible : Visibility.Collapsed;
        updating = true;
        try
        {
            toggle.IsOn = state?.Kind == LoginKind.Enabled;
            // Off while the registry is being read for the first time, when it cannot be read, and when this copy has nothing to switch.
            toggle.IsEnabled = state is { CanChange: true };
        }
        finally
        {
            updating = false;
        }
        stateText.Text = unreadable ?? LoginWords.For(state);
        // A control that turns itself off or away drops the keyboard to WinUI's choice: hand it to what the person can use next. The switch hands it to
        // Startup apps, or else Refresh; Startup apps, once the entry is on again, hands it back to the switch.
        Control? next = null;
        if (ReferenceEquals(focused, toggle) && !toggle.IsEnabled) next = startupApps.Visibility == Visibility.Visible ? startupApps : refresh;
        else if (ReferenceEquals(focused, startupApps) && startupApps.Visibility != Visibility.Visible) next = toggle.IsEnabled ? toggle : refresh;
        if (next is not null)
        {
            UpdateLayout();
            _ = next.Focus(FocusState.Keyboard);
        }
    }

    // What a change failed with, in one line, said to a screen reader as the outcome of what was just done. It stays until the person acts again (a change or Refresh).
    private void Fail(string sentence, LoginKind? about = null)
    {
        error.Show(sentence);
        error.Say(refusal: true);
        shownFailure = sentence;
        failureAbout = about;
        ApplyMark();
    }

    private void ClearError()
    {
        error.Hide();
        shownFailure = null;
        failureAbout = null;
        ApplyMark();
    }

    // UI Automation's own words: the switch's data is not valid while a change failed or the registry cannot be read, and its status says why.
    private void ApplyMark()
    {
        var why = shownFailure ?? unreadable;
        AutomationProperties.SetIsDataValidForForm(toggle, why is null);
        AutomationProperties.SetItemStatus(toggle, why ?? "");
    }
}
