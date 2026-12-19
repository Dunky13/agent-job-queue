using System.Runtime.InteropServices;

namespace AgentQueue;

internal static class NativeMessage
{
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int MessageBoxW(IntPtr hwnd, string text, string caption, uint type);

    public static int Show(string caption, string text) => MessageBoxW(IntPtr.Zero, text, caption, 0x10);
}
