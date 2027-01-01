# Third-party software

The dashboard includes a locally bundled copy of Zod 4.6.7, released under the MIT license. Its license is preserved in [ZOD-LICENSE](remote/static/vendor/ZOD-LICENSE). The bundle entry point includes its rebuild command and build dependency versions.

The Go executables include the Go runtime and the modules pinned in `go.mod` and `go.sum`, including modernc SQLite, Gorilla CSRF and SecureCookie, Google UUID and shlex, Go extended libraries, the plist encoder, and YAML. The installer includes the dependencies' license and notice files in its `source/licenses` directory and preserves them in the installed support directory. Zod's license is also embedded with the dashboard assets.

GitHub Actions and JavaScript development tools are build and test dependencies; they are not embedded in the installer payload. The installed product does not require Pueue, Python, uv, a Caddy executable, or a Go toolchain.

The app embeds Sparkle 2.10.1, which installs updates in place. Sparkle is released under the MIT license, and its license file also lists the licenses of the external code it bundles. That text is preserved as `source/licenses/Sparkle-LICENSE` in the app and installed support directory.

The Windows app embeds NetSparkleUpdater 3.1.0 (the update engine, strict mode, with its own screens) and its one dependency, NetSparkleUpdater.Chaos.NaCl 0.9.4 (the Ed25519 verifier). NetSparkle is by Deadpikle and Dirk Eisenberg, and Chaos.NaCl by CodesInChaos and Deadpikle; both are released under the MIT license. The Windows installer carries this file next to the app. The license text of both, from their packages:

> The MIT License
>
> Copyright (c) 2010 - 2025 Deadpikle, Dirk Eisenberg and the NetSparkle contributors; Copyright (c) 2024 Deadpikle; Chaos.NaCl copyright (c) CodesInChaos.
>
> Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:
>
> The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.
>
> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

The project homepage serves Bagel Fat One and Bricolage Grotesque, both under the SIL Open Font License 1.1. Their licenses are next to the fonts in `site/fonts`. The README banner in `docs/images/readme` embeds Bagel Fat One under the same license. The fonts are not part of the app or installer.
