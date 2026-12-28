# Third-Party Notices / 第三方许可与声明

BotsTeam itself is licensed under the [Apache License 2.0](LICENSE). The components
below keep their own licenses; the Apache License does not replace them.

BotsTeam 主项目采用 Apache-2.0 许可。下列第三方组件仍适用各自的许可证，不因主项目许可而改变。

Versions are those pinned in this repository for BotsTeam 1.1.0.

## Summary

| Component | Version | License | Where it is used |
|---|---|---|---|
| [PI-Desktop](https://github.com/vastsa/PI-Desktop) `browser-cdp` (modified) | source revision `79fb39b4` | **LGPL-3.0** | `desktop/vendor/pi-browser-cdp/`, desktop apps |
| [Pi](https://github.com/earendil-works/pi) coding agent | 1.11.0 | MIT, plus bundled components listed below | `resources/pi-engine/`, desktop apps |
| [Electron](https://github.com/electron/electron), including Chromium and Node.js | 43.4.1 | MIT; Chromium and others have their own licenses | desktop apps |
| [marked](https://github.com/markedjs/marked) | 18.1.2 | MIT, with BSD-3-Clause Markdown portions | `web/vendor/`, embedded in the backend |
| [models.dev](https://github.com/anomalyco/models.dev) catalog data | snapshot 2026-12-14 | MIT | `internal/modelcatalog/`, embedded in the backend |
| [go-sqlite3](https://github.com/mattn/go-sqlite3) | 1.14.52 | MIT; bundled SQLite is public domain | backend |
| [pkg/sftp](https://github.com/pkg/sftp) | 1.13.9 | BSD-2-Clause | backend, SSH helper |
| [kr/fs](https://github.com/kr/fs) | 0.1.0 | BSD-3-Clause | backend, SSH helper |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | 0.45.0 | BSD-3-Clause | backend, SSH helper |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | 0.38.0 | BSD-3-Clause | backend, SSH helper |
| [rsc.io/qr](https://pkg.go.dev/rsc.io/qr) | 0.2.0 | BSD-3-Clause | backend |
| [Go](https://go.dev) runtime and standard library | 1.27.3 | BSD-3-Clause | all Go binaries |

`golang.org/x/net` 0.47.0 (BSD-3-Clause) is also listed in `go.mod`, but no package from it
is compiled into the binaries.

## PI-Desktop browser module (LGPL-3.0)

`desktop/vendor/pi-browser-cdp/` is a modified copy of PI-Desktop's `browser-cdp.ts` and is
**not** covered by the Apache License. The directory contains the source, the generated
module, the full LGPL-3.0 (`LICENSE`) and GPL-3.0 (`COPYING.GPL-3.0`) texts, and a
[NOTICE](desktop/vendor/pi-browser-cdp/NOTICE) with the origin, every BotsTeam change and
the steps to rebuild and replace the module.

Desktop apps ship the same directory unarchived under `app/desktop/vendor/pi-browser-cdp/`,
with the build manifests in `app/build-source/`, so you can replace the module.

## Pi engine

The macOS release tree is tracked in `resources/pi-engine/`; the Windows x64 archive is
downloaded and verified when the Windows app is built. Both are official Pi 1.11.0
releases with one example removed (see below) and no other changes, except that macOS
builds re-sign the bundled executables. The macOS release tree has no license file, so
the MIT text from the `v1.11.0` tag is provided as
[PI-ENGINE-LICENSE.txt](resources/packaging/PI-ENGINE-LICENSE.txt)
(`Copyright (c) 2026 Earendil Inc.`). Earlier Pi releases, such as 1.0.0 to 1.6.0, carried
`Copyright (c) 2025 Mario Zechner` under the same license; Mario Zechner is still the
package author.

The Pi executable is built with [Bun](https://github.com/oven-sh/bun) 1.4.4. Bun is MIT
licensed and includes components under other licenses, among them JavaScriptCore
(LGPL-2.0); see [Bun's license page](https://bun.sh/docs/project/licensing).

Pi declares these direct third-party dependencies. Its archives do not include a list of
indirect ones.

| License | Packages |
|---|---|
| MIT | brace-expansion 5.0.12, chalk 6.0.0, cross-spawn 7.1.2, ignore 7.0.8, jiti 2.7.0, proper-lockfile 4.1.2, quickjs-wasi 3.6.2, typebox 1.3.27, undici 8.12.4 |
| ISC | hosted-git-info 9.0.3, semver 7.8.5, yaml 2.9.0 |
| BSD-3-Clause | diff 8.0.4, highlight.js 10.7.3 |
| Apache-2.0 | @silvia-odwyer/photon-node 0.3.4 (`photon_rs_bg.wasm`), lovely-mermaid 0.3.3 |
| BlueOak-1.0.0 | minimatch 11.0.13 |

Pi's HTML export (`export-html/vendor/`) also contains marked 18.0.11 (MIT), highlight.js
11.9.0 (BSD-3-Clause) and marked-cjk-friendly 0.1.2 (MIT, Copyright (c) 2024 Tatsunori
Uchino, and authors and contributors of original packages).

### Removed DOOM example

Upstream Pi includes a `doom-overlay` example with binaries compiled from the GPL-2.0
project [doomgeneric](https://github.com/ozkl/doomgeneric). BotsTeam removes the whole
example: it is not in the current source tree or in desktop apps built from it.

## Electron and Chromium

Electron is MIT licensed (Copyright (c) Electron contributors, Copyright (c) 2013-2020
GitHub Inc.). Its license and the full Chromium notices ship with each desktop app:

- macOS: `electron-LICENSE.txt` and `LICENSES.chromium.html` in `BotsTeam.app/Contents/Resources/`
- Windows: `LICENSE` and `LICENSES.chromium.html` beside `BotsTeam.exe`

## models.dev

Copyright (c) 2025 models.dev. The MIT text is in
[internal/modelcatalog/LICENSE](internal/modelcatalog/LICENSE) and ships as
`models.dev-LICENSE.txt`; the data source is described in `models.dev-NOTICE.md`.

## Android app

The Android app has no third-party runtime libraries. The repository includes the Gradle
Wrapper (Apache-2.0). Tests use JUnit 4.13.2 (EPL-1.0) and org.json 20240303 (public
domain); neither is part of the APK.

## Development tools

These are installed by `npm ci` and are not shipped: `@electron/packager` 20.3.0
(BSD-2-Clause) and TypeScript 5.9.3 (Apache-2.0).

## License texts

### Go, golang.org/x/crypto, golang.org/x/sys

```text
Copyright 2009 The Go Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

These projects also provide an additional patent grant in their `PATENTS` files.

### kr/fs

```text
Copyright (c) 2012 The Go Authors. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google Inc. nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

### rsc.io/qr

```text
Copyright (c) 2009 The Go Authors. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google Inc. nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

### pkg/sftp

```text
Copyright (c) 2013, Dave Cheney
All rights reserved.

Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met:

 * Redistributions of source code must retain the above copyright notice, this list of conditions and the following disclaimer.
 * Redistributions in binary form must reproduce the above copyright notice, this list of conditions and the following disclaimer in the documentation and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

### go-sqlite3

```text
The MIT License (MIT)

Copyright (c) 2014 Yasuhiro Matsumoto

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### marked

```text
# License information

## Contribution License Agreement

If you contribute code to this project, you are implicitly allowing your code
to be distributed under the MIT license. You are also implicitly verifying that
all code is your original work. `</legalese>`

## Marked

Copyright (c) 2018+, MarkedJS (https://github.com/markedjs/)
Copyright (c) 2011-2018, Christopher Jeffrey (https://github.com/chjj/)

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.

## Markdown

Copyright © 2004, John Gruber
http://daringfireball.net/
All rights reserved.

Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met:

* Redistributions of source code must retain the above copyright notice, this list of conditions and the following disclaimer.
* Redistributions in binary form must reproduce the above copyright notice, this list of conditions and the following disclaimer in the documentation and/or other materials provided with the distribution.
* Neither the name “Markdown” nor the names of its contributors may be used to endorse or promote products derived from this software without specific prior written permission.

This software is provided by the copyright holders and contributors “as is” and any express or implied warranties, including, but not limited to, the implied warranties of merchantability and fitness for a particular purpose are disclaimed. In no event shall the copyright owner or contributors be liable for any direct, indirect, incidental, special, exemplary, or consequential damages (including, but not limited to, procurement of substitute goods or services; loss of use, data, or profits; or business interruption) however caused and on any theory of liability, whether in contract, strict liability, or tort (including negligence or otherwise) arising in any way out of the use of this software, even if advised of the possibility of such damage.
```

### highlight.js (Pi HTML export)

```text
BSD 3-Clause License

Copyright (c) 2006, Ivan Sagalaev.
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

* Redistributions of source code must retain the above copyright notice, this
  list of conditions and the following disclaimer.

* Redistributions in binary form must reproduce the above copyright notice,
  this list of conditions and the following disclaimer in the documentation
  and/or other materials provided with the distribution.

* Neither the name of the copyright holder nor the names of its
  contributors may be used to endorse or promote products derived from
  this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```
