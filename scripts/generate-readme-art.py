#!/usr/bin/env python3
"""Writes the README banner and buttons to docs/images/readme.

GitHub strips <style>, style= and class from README HTML, so the styling lives in SVG files
that the README loads as images. Those images get no scripts, external fetches or clickable
links, so the display font and app icon are embedded as data URIs.
Run: python3 scripts/generate-readme-art.py
"""
import base64
import pathlib

ROOT = pathlib.Path(__file__).resolve().parents[1]
OUT = ROOT / "docs/images/readme"

# Homepage palette from site/style.css.
OX, GOLD, CREAM, TOM, PINK, INK, SAGE = "#4a0e1a", "#e9b53c", "#f5ead2", "#e5503a", "#f1a7b6", "#1e0a0e", "#8fb08a"
DISPLAY = '"Bagel Fat One","Arial Black",Impact,sans-serif'
BODY = '"Avenir Next","Segoe UI",system-ui,-apple-system,sans-serif'
MONO = 'ui-monospace,"SF Mono",Menlo,Consolas,monospace'
FONT = base64.b64encode((ROOT / "site/fonts/bagel-fat-one.woff2").read_bytes()).decode()
ICON = base64.b64encode((ROOT / "remote/static/app-icon.png").read_bytes()).decode()

# Four agents work continuously; their heavy jobs take turns in two slots on an 800px track.
AGENTS = [("Codex · web", TOM), ("Claude · api", GOLD), ("Codex · ios", SAGE), ("Claude · docs", PINK)]
JOBS = [  # agent, slot, submitted, started, finished, label
    (0, 0, 10, 20, 230, "npm run build"),
    (1, 1, 50, 60, 300, "go test ./..."),
    (2, 0, 100, 240, 520, "xcodebuild test"),
    (3, 1, 280, 310, 420, "site build"),
    (0, 1, 360, 430, 700, "playwright"),
    (1, 0, 470, 530, 770, "go vet + race"),
]


def svg(width, height, body, label, font=False):
    notice = "<!-- Embeds Bagel Fat One, SIL Open Font License 1.1: site/fonts/bagel-fat-one-OFL.txt -->" if font else ""
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width} {height}" width="{width}" height="{height}" '
            f'role="img" aria-label="{label}">{notice}{body}</svg>\n')


def timeline(x0, y0):
    """Returns the timeline markup, its CSS and its height.

    The finished timeline shows faintly; one animated clip sweeps a solid copy across it,
    so a still frame or reduced motion still reads.
    """
    tx, tw = x0 + 210, 800
    row = lambda agent: y0 + 20 + agent * 34
    slots = row(4) + 26
    rows, labels = "", ""
    for i, (name, colour) in enumerate(AGENTS):
        labels += f'<text x="{x0}" y="{row(i) + 5}" class="b" font-size="19" font-weight="600" fill="{INK}">{name}</text>'
        rows += f'<line x1="{tx}" y1="{row(i)}" x2="{tx + tw}" y2="{row(i)}" stroke="{colour}" stroke-width="6" stroke-linecap="round" opacity=".45"/>'
    rows += f'<line x1="{x0}" y1="{slots - 22}" x2="{tx + tw}" y2="{slots - 22}" stroke="{INK}" stroke-opacity=".25" stroke-dasharray="4 6"/>'
    for s in range(2):
        y = slots + s * 52
        labels += f'<text x="{x0}" y="{y + 26}" class="b" font-size="19" font-weight="800" fill="{INK}">Slot {s + 1}</text>'
        rows += f'<rect x="{tx}" y="{y}" width="{tw}" height="40" rx="10" fill="{INK}" fill-opacity=".07"/>'
    for agent, slot, submitted, started, finished, label in JOBS:
        colour, y = AGENTS[agent][1], row(agent)
        if started - submitted > 12:  # dotted: waiting for a free slot
            rows += f'<line x1="{tx + submitted}" y1="{y}" x2="{tx + started}" y2="{y}" stroke="{INK}" stroke-width="6" stroke-dasharray="2 7" stroke-linecap="round"/>'
        rows += f'<path d="M{tx + submitted} {y - 9}l9 9-9 9-9-9z" fill="{colour}" stroke="{INK}" stroke-width="2"/>'
        y = slots + slot * 52
        rows += (f'<rect x="{tx + started}" y="{y}" width="{finished - started}" height="40" rx="10" fill="{colour}" stroke="{INK}" stroke-width="2.5"/>'
                 f'<text x="{tx + started + 12}" y="{y + 26}" class="m" font-size="17" font-weight="700" fill="{INK}">{label}</text>')
    height = slots + 2 * 52 - y0
    body = (f'<clipPath id="reveal"><rect class="sweep" x="{tx - 20}" y="{y0 - 20}" width="{tw + 40}" height="{height + 40}"/></clipPath>'
            f'<g opacity=".22">{rows}</g><g clip-path="url(#reveal)">{rows}</g>{labels}'
            f'<line class="cursor" x1="{tx}" y1="{y0 - 6}" x2="{tx}" y2="{y0 + height + 6}" stroke="{TOM}" stroke-width="3"/>')
    css = (".sweep{transform-box:fill-box;transform-origin:left;animation:sweep 12s linear infinite}"
           ".cursor{animation:cursor 12s linear infinite}"
           "@keyframes sweep{0%{transform:scaleX(0)}75%,100%{transform:scaleX(1)}}"
           f"@keyframes cursor{{0%{{transform:translateX(0);opacity:1}}75%{{transform:translateX({tw}px);opacity:1}}80%,100%{{transform:translateX({tw}px);opacity:0}}}}")
    return body, css, height


def hero():
    width, height = 1200, 640
    body, css, th = timeline(100, 300)
    style = (f'<style>@font-face{{font-family:"Bagel Fat One";src:url(data:font/woff2;base64,{FONT}) format("woff2")}}'
             f".b{{font-family:{BODY}}}.m{{font-family:{MONO}}}{css}"
             f".hero{{display:flex;gap:28px;align-items:center;color:{CREAM}}}"
             f".hero img{{border-radius:24px;box-shadow:6px 6px 0 {INK}}}"
             f".hero h1{{font:96px/1 {DISPLAY};margin:0;color:{CREAM}}}"
             f".hero p{{font:600 34px/1.2 {BODY};margin:12px 0 0}}.hero em{{font-style:normal;color:{GOLD}}}"
             "@media (prefers-reduced-motion:reduce){*{animation:none!important}}</style>")
    head = (f'<foreignObject x="64" y="40" width="1072" height="200"><div xmlns="http://www.w3.org/1999/xhtml" class="hero">'
            f'<img src="data:image/png;base64,{ICON}" alt="" width="104" height="104"/>'
            f'<div><h1>Agent Queue</h1><p>Agents think in parallel. <em>Builds take turns.</em></p></div></div></foreignObject>')
    card = (f'<rect x="72" y="260" width="1072" height="{th + 80}" rx="22" fill="{INK}"/>'
            f'<rect x="64" y="252" width="1072" height="{th + 80}" rx="22" fill="{CREAM}" stroke="{INK}" stroke-width="4"/>')
    return svg(width, height, f'{style}<rect width="{width}" height="{height}" fill="{OX}"/>{head}{card}{body}',
               "Agent Queue. Agents think in parallel, builds take turns: four agents keep working while their heavy jobs share two slots",
               font=True)


def button(text, fill):
    width = 12 * len(text) + 90
    body = (f'<rect x="6" y="6" width="{width - 6}" height="58" rx="29" fill="{INK}"/>'
            f'<rect x="1" y="1" width="{width - 8}" height="56" rx="28" fill="{fill}" stroke="{INK}" stroke-width="2.5"/>'
            f'<text x="{(width - 6) / 2}" y="37" text-anchor="middle" font-family=\'{BODY}\' font-size="22" font-weight="800" fill="{INK}">{text}</text>')
    return svg(width, 66, body, text)


if __name__ == "__main__":
    OUT.mkdir(parents=True, exist_ok=True)
    (OUT / "hero.svg").write_text(hero())
    (OUT / "download.svg").write_text(button("Download for macOS", GOLD))
    (OUT / "guides.svg").write_text(button("Read the guides", CREAM))
