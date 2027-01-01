#!/usr/bin/env python3
"""A screenshot of the whole KDE workspace through KWin's own ScreenShot2 service (no Spectacle, no Wayland capture protocol: the
virtual KWin has none). Needs KWin started with KWIN_SCREENSHOT_NO_PERMISSION_CHECKS=1.  kde-shot.py FILE.png"""
import os
import sys
import threading
import gi

gi.require_version("Gio", "2.0")
gi.require_version("GdkPixbuf", "2.0")
from gi.repository import GLib, Gio, GdkPixbuf  # noqa: E402

bus = Gio.bus_get_sync(Gio.BusType.SESSION)
read_end, write_end = os.pipe()
chunks = []


def drain():
    with os.fdopen(read_end, "rb") as pipe:
        while True:
            block = pipe.read(1 << 16)
            if not block:
                break
            chunks.append(block)


reader = threading.Thread(target=drain, daemon=True)
reader.start()
fds = Gio.UnixFDList()
index = fds.append(write_end)
reply, _ = bus.call_with_unix_fd_list_sync(
    "org.kde.KWin", "/org/kde/KWin/ScreenShot2", "org.kde.KWin.ScreenShot2", "CaptureWorkspace",
    GLib.Variant("(a{sv}h)", ({"native-resolution": GLib.Variant("b", True)}, index)), GLib.VariantType("(a{sv})"),
    Gio.DBusCallFlags.NONE, 20000, fds, None)
os.close(write_end)
reader.join(30)
if reader.is_alive():
    sys.exit('KWin did not finish writing the picture')
meta = {key: value for key, value in reply.unpack()[0].items()}
width, height, stride = int(meta["width"]), int(meta["height"]), int(meta["stride"])
data = bytearray(b"".join(chunks))
# QImage's 32 bit formats are BGRA in memory on little-endian machines.
data[0::4], data[2::4] = data[2::4], data[0::4]
pixbuf = GdkPixbuf.Pixbuf.new_from_bytes(GLib.Bytes.new(bytes(data)), GdkPixbuf.Colorspace.RGB, True, 8, width, height, stride)
for attempt in range(5):
    try:
        pixbuf.savev(sys.argv[1], "png", [], [])
        break
    except GLib.Error:
        if attempt == 4:
            raise
print(f"{sys.argv[1]}: {width}x{height}")
