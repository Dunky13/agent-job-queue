using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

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

    public GeneralPage(LoginItem login, IDesktop desktop)
    {
        this.login = login;
        this.desktop = desktop;
        refresh = Ui.Named(new Button { Content = "Refresh" }, "Refresh");
        refresh.Click += (_, _) => Fault.Run(ReadAsync);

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
        Loaded += (_, _) => Fault.Run(ReadAsync);
    }

    /// <summary>The window came back to the front: another tool may have changed the entry meanwhile.</summary>
    internal void Reactivated()
    {
        if (IsLoaded) Fault.Run(ReadAsync);
    }

    // Reads the registry off the UI thread; a read that cannot be made says why, and the switch cannot be used.
    internal async Task ReadAsync()
    {
        if (reading) return;
        reading = true;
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
        state = read;
        unreadable = problem is null ? null : LoginWords.UnreadableBecause(problem);
        if (problem is null) ClearError();
        else Fail(unreadable!);
        Show();
#if TEST_HOOKS
        firstRead.TrySetResult();
#endif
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
            failure ??= unreadable;
        }
        finally
        {
            changing = false;
        }
        // Asked on, and the entry reads back as not on: Windows (or another tool) is keeping it off, and that is said as the outcome.
        if (failure is null && wanted && state?.Kind != LoginKind.Enabled) failure = LoginWords.For(state);
        Show();
        if (failure is not null) Fail(failure);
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
        startupApps.Visibility = state?.Kind == LoginKind.TurnedOffInStartupApps ? Visibility.Visible : Visibility.Collapsed;
    }

    // What failed, in one line, said to a screen reader as the outcome of what was just done; the switch is marked invalid until the next change or read.
    private void Fail(string sentence)
    {
        error.Show(sentence);
        error.Say(refusal: true);
        AutomationProperties.SetIsDataValidForForm(toggle, false);
        AutomationProperties.SetItemStatus(toggle, sentence);
    }

    private void ClearError()
    {
        error.Hide();
        AutomationProperties.SetIsDataValidForForm(toggle, true);
        AutomationProperties.SetItemStatus(toggle, "");
    }
}
