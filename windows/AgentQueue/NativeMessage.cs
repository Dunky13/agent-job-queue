using System.Runtime.InteropServices;

namespace AgentQueue;

internal static class NativeMessage
{
    // MB_ICONERROR, MB_ICONWARNING, MB_ICONINFORMATION
    public const uint Error = 0x10, Warning = 0x30, Information = 0x40;

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int MessageBoxW(IntPtr hwnd, string text, string caption, uint type);

    public static int Show(string caption, string text, uint icon = Error) => MessageBoxW(IntPtr.Zero, text, caption, icon);
}
