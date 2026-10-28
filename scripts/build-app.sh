#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

cd "$ROOT_DIR"

echo "=== 1. 编译 Go 核心控制面服务 (BotsTeam-backend) ==="
mkdir -p build
GO_BIN="${GO:-$(command -v go 2>/dev/null || echo "/opt/homebrew/bin/go")}"
"$GO_BIN" build -ldflags="-s -w" -o build/BotsTeam-backend .
echo "Go 核心编译完成: $(du -h build/BotsTeam-backend)"

echo "=== 2. 编译 macOS 原生沉浸式桌面客户端窗口 (Cocoa + WKWebView) ==="
swiftc -O -framework Cocoa -framework WebKit -o build/BotsTeam scripts/app_launcher.swift
echo "原生 App 窗口启动器编译完成: $(du -h build/BotsTeam)"

echo "=== 3. 准备应用图标与元数据 (AppIcon & Plist) ==="
mkdir -p build
cp resources/packaging/Info.plist build/Info.plist
cp resources/packaging/PkgInfo build/PkgInfo
plutil -lint build/Info.plist
# Always refresh the tracked icon; a previous local build may contain old art.
if [ -f "resources/packaging/AppIcon.icns" ]; then
    cp resources/packaging/AppIcon.icns build/AppIcon.icns
else
    python3 scripts/make-icon.py
fi
echo "=== 4. 构造 macOS 原生 App Bundle 目录结构 ==="
APP_NAME="BotsTeam.app"
rm -rf "$APP_NAME"
mkdir -p "$APP_NAME/Contents/MacOS"
mkdir -p "$APP_NAME/Contents/Resources/pi-engine"

# 复制原生 App 可执行文件与后台服务
cp build/BotsTeam "$APP_NAME/Contents/MacOS/BotsTeam"
cp build/BotsTeam-backend "$APP_NAME/Contents/MacOS/BotsTeam-backend"
chmod +x "$APP_NAME/Contents/MacOS/BotsTeam"
chmod +x "$APP_NAME/Contents/MacOS/BotsTeam-backend"

# 复制 Info.plist 与 PkgInfo
cp build/Info.plist "$APP_NAME/Contents/Info.plist"
cp build/PkgInfo "$APP_NAME/Contents/PkgInfo"

# 复制应用图标
cp build/AppIcon.icns "$APP_NAME/Contents/Resources/AppIcon.icns"
cp internal/modelcatalog/LICENSE "$APP_NAME/Contents/Resources/models.dev-LICENSE.txt"
cp internal/modelcatalog/README.md "$APP_NAME/Contents/Resources/models.dev-NOTICE.md"

# 复制嵌入的独立 Pi 侧车 (供 App 独立调用，无需用户安装 Node/Pi)
PI_SOURCE="resources/pi-engine/pi"
PI_BUNDLED="$APP_NAME/Contents/Resources/pi-engine/pi"
if [ ! -f "$PI_SOURCE" ] || ! file "$PI_SOURCE" | grep -q 'Mach-O'; then
    echo "缺少 macOS 独立 Pi 可执行文件: $PI_SOURCE；拒绝打包 PATH/npm 启动脚本。" >&2
    exit 1
fi
cp "$PI_SOURCE" "$PI_BUNDLED"
chmod +x "$PI_BUNDLED"
# Resources 中的无扩展名引擎不一定被 --deep 识别；先显式签名。
# 只签名打包副本，不修改跟踪的独立发行件及其嵌入资源。
codesign --force --sign - --identifier com.chi.botsteam.pi "$PI_BUNDLED"
codesign --verify --strict "$PI_BUNDLED"
"$PI_BUNDLED" --version
echo "已打包并校验独立 Pi 侧车: $PI_BUNDLED"
echo "=== 5. macOS 代码签名 (本地 Ad-hoc，不等于公证或 TCC 授权) ==="
codesign --force --deep --sign - --identifier com.chi.botsteam "$APP_NAME"

echo "=== 6. 校验 App 签名与权限束标识符 ==="
codesign --verify --deep --strict "$APP_NAME"
codesign --verify --strict "$PI_BUNDLED"
codesign -dv --verbose=4 "$APP_NAME" 2>&1 | grep -E "Identifier|Signature|Format|CodeDirectory"

echo "=========================================================="
echo "🎉 BotsTeam 原生桌面客户端封装完成！"
echo "• 路径: $ROOT_DIR/$APP_NAME"
echo "• 风格: Grok Bot 纯黑沉浸式流线型界面 (如同 PI-Desktop / Codex 桌面客户端)"
echo "• 认证: 本地免密直通，无需繁琐 Token 输入"
echo "• 窗口: 原生 macOS 独立窗口 (Cocoa + WKWebView)，非外部浏览器"
echo "• 启动方式: open BotsTeam.app 或在终端执行 ./$APP_NAME/Contents/MacOS/BotsTeam"
echo "=========================================================="
