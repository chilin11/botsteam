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
if [ ! -f "build/Info.plist" ] && [ -f "resources/packaging/Info.plist" ]; then
    cp resources/packaging/Info.plist build/Info.plist
fi
if [ ! -f "build/PkgInfo" ] && [ -f "resources/packaging/PkgInfo" ]; then
    cp resources/packaging/PkgInfo build/PkgInfo
fi
if [ ! -f "build/AppIcon.icns" ]; then
    if [ -f "resources/packaging/AppIcon.icns" ]; then
        cp resources/packaging/AppIcon.icns build/AppIcon.icns
    elif command -v python3 >/dev/null 2>&1; then
        python3 scripts/make-icon.py
    fi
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

# 复制嵌入的独立 Pi 侧车 (供 App 独立调用，无需用户安装 Node/Pi)
if [ -f "resources/pi-engine/pi" ]; then
    cp resources/pi-engine/pi "$APP_NAME/Contents/Resources/pi-engine/pi"
    chmod +x "$APP_NAME/Contents/Resources/pi-engine/pi"
    echo "已打包独立 Pi 侧车: $APP_NAME/Contents/Resources/pi-engine/pi"
elif command -v pi >/dev/null 2>&1; then
    PI_PATH=$(command -v pi)
    cp "$PI_PATH" "$APP_NAME/Contents/Resources/pi-engine/pi"
    chmod +x "$APP_NAME/Contents/Resources/pi-engine/pi"
    echo "已从系统环境打包 Pi 侧车: $PI_PATH"
fi
echo "=== 5. macOS 代码签名 (Ad-hoc 签名以建立 App TCC 权限信任身份) ==="
codesign --force --deep --sign - --identifier com.chi.botsteam "$APP_NAME"

echo "=== 6. 校验 App 签名与权限束标识符 ==="
codesign -dv --verbose=4 "$APP_NAME" 2>&1 | grep -E "Identifier|Signature|Format|CodeDirectory"

echo "=========================================================="
echo "🎉 BotsTeam 原生桌面客户端封装完成！"
echo "• 路径: $ROOT_DIR/$APP_NAME"
echo "• 风格: Grok Bot 纯黑沉浸式流线型界面 (如同 PI-Desktop / Codex 桌面客户端)"
echo "• 认证: 本地免密直通，无需繁琐 Token 输入"
echo "• 窗口: 原生 macOS 独立窗口 (Cocoa + WKWebView)，非外部浏览器"
echo "• 启动方式: open BotsTeam.app 或在终端执行 ./$APP_NAME/Contents/MacOS/BotsTeam"
echo "=========================================================="
