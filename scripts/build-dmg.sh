#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

cd "$ROOT_DIR"

APP_NAME="BotsTeam.app"
VOLUME_NAME="BotsTeam"
DMG_NAME="BotsTeam.dmg"
STAGING_DIR="${PI_SCRATCH_DIR:-/tmp}/botsteam-dmg-staging"
TEMP_DMG="${PI_SCRATCH_DIR:-/tmp}/botsteam-temp.dmg"

echo "=== 1. 检查 Electron 应用与签名 ==="
if [ ! -f "$APP_NAME/Contents/Resources/app/desktop/main.cjs" ]; then
    echo "未发现 Electron $APP_NAME，开始执行构建脚本..."
    ./scripts/build-app.sh
fi

echo "校验 $APP_NAME 代码签名..."
codesign --verify --deep --strict "$APP_NAME"

echo "=== 2. 生成 DMG 视觉背景底图 ==="
mkdir -p build
if command -v python3 >/dev/null 2>&1 && python3 -c "import PIL" >/dev/null 2>&1; then
    python3 scripts/make-dmg-bg.py build/dmg-background.png
elif [ -f "resources/packaging/dmg-background.png" ]; then
    cp resources/packaging/dmg-background.png build/dmg-background.png
fi
echo "=== 3. 准备临时打包镜像内容目录 ==="
rm -rf "$STAGING_DIR"
mkdir -p "$STAGING_DIR"

echo "复制 $APP_NAME 到镜像暂存区..."
cp -R "$APP_NAME" "$STAGING_DIR/"

echo "创建 /Applications 应用程序软链接..."
ln -s /Applications "$STAGING_DIR/Applications"

echo "放置隐藏背景图片..."
mkdir -p "$STAGING_DIR/.background"
cp build/dmg-background.png "$STAGING_DIR/.background/background.png"

echo "=== 4. 创建可读写临时磁盘镜像 (UDRW) ==="
rm -f "$TEMP_DMG" "$DMG_NAME"
hdiutil create -ov -fs HFS+ -srcfolder "$STAGING_DIR" -volname "$VOLUME_NAME" -format UDRW "$TEMP_DMG"

if [ "${BOTSTEAM_DMG_NO_FINDER:-0}" != "1" ]; then
    echo "=== 5. 挂载镜像并定制 Finder 视窗布局 (拖拽指引) ==="
    MOUNT_OUTPUT=$(hdiutil attach -readwrite -noverify -noautoopen "$TEMP_DMG")
    DEVICE=$(echo "$MOUNT_OUTPUT" | grep '^/dev/' | head -1 | awk '{print $1}')
    MOUNT_DIR=$(echo "$MOUNT_OUTPUT" | grep '/Volumes/' | awk -F '/Volumes/' '{print "/Volumes/" $2}')

    if [ -z "$MOUNT_DIR" ]; then
        MOUNT_DIR="/Volumes/$VOLUME_NAME"
    fi

    echo "镜像已挂载至: $MOUNT_DIR ($DEVICE)"
    echo "配置 Finder 图标坐标与背景..."
    osascript -e '
on run argv
    set volName to item 1 of argv
    try
        tell application "Finder"
            tell disk volName
                open
                set current view of container window to icon view
                set toolbar visible of container window to false
                set statusbar visible of container window to false
                set the bounds of container window to {400, 200, 1060, 620}
                set theViewOptions to the icon view of container window
                set arrangement of theViewOptions to not arranged
                set icon size of theViewOptions to 110
                try
                    set background picture of theViewOptions to file ".background:background.png"
                end try
                set position of item "BotsTeam.app" of container window to {170, 200}
                set position of item "Applications" of container window to {490, 200}
                update without registering applications
                delay 1
                close
            end tell
        end tell
    on error errMsg
        -- 允许在无界面环境下容错
        return errMsg
    end try
    return "ok"
end run
' "$VOLUME_NAME" || true

    sync || true
    sleep 1
    for attempt in 1 2 3 4 5; do
        if hdiutil detach "$DEVICE" -force 2>/dev/null || hdiutil detach "$MOUNT_DIR" -force 2>/dev/null; then
            break
        fi
        sleep 2
    done
else
    echo "=== 5. 跳过 Finder 视窗定制 (BOTSTEAM_DMG_NO_FINDER=1) ==="
fi
echo "=== 6. 转换为高压缩只读发布镜像 ($DMG_NAME) ==="
hdiutil convert "$TEMP_DMG" -format UDZO -imagekey zlib-level=9 -o "$DMG_NAME" -ov
rm -f "$TEMP_DMG"
rm -rf "$STAGING_DIR"

echo "=== 7. 对 DMG 进行代码签名 ==="
codesign --force --sign - "$DMG_NAME" || true

echo "=========================================================="
echo "🎉 BotsTeam macOS 拖拽式 DMG 镜像打包完成！"
echo "• 镜像路径: $ROOT_DIR/$DMG_NAME"
echo "• 镜像大小: $(du -sh "$DMG_NAME" | awk '{print $1}')"
echo "• 包含内容: BotsTeam.app + /Applications 替身链接"
echo "• 安装方式: 双击打开 DMG，将 BotsTeam 拖入 Applications 即可！"
echo "=========================================================="
