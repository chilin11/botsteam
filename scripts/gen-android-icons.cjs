// Usage: node scripts/gen-android-icons.cjs — extract desktop SVG icon paths from web/appearance.js into Android VectorDrawables.
const fs = require("fs"), path = require("path");
const repo = path.resolve(__dirname, "..");
const src = fs.readFileSync(path.join(repo, "web/appearance.js"), "utf8");
const block = src.slice(src.indexOf("const icons = {") + "const icons = ".length, src.indexOf("};", src.indexOf("const icons = {")) + 1);
const icons = Function(`return (${block});`)();
Object.assign(icons, {
  copy: ["M9 9h11v12H9z", "M5 15H4V3h12v2"],
  more: ["M5 12h.01", "M12 12h.01", "M19 12h.01"],

});
const wanted = ["mark", "sidebar", "search", "plus", "close", "folder", "file", "settings", "bot", "chat", "arrowUp", "stop", "chevronDown", "chevron-left", "chevron-right", "refresh", "shield", "check", "warning", "pencil", "archive", "download", "code", "eye", "eyeOff", "globe", "copy", "more"];
const out = path.join(repo, "android/app/src/main/res/drawable");
for (const name of wanted) {
  const paths = icons[name]; if (!paths) throw new Error("missing " + name);
  const width = name === "more" ? 2.8 : 1.65;
  const body = paths.map(d => `    <path android:pathData="${d}" android:fillColor="#00000000" android:strokeColor="#FFFFFFFF" android:strokeWidth="${width}" android:strokeLineCap="round" android:strokeLineJoin="round" />`).join("\n");
  const file = "ic_" + name.replace(/([A-Z])/g, "_$1").replace(/-/g, "_").toLowerCase() + ".xml";
  fs.writeFileSync(path.join(out, file), `<?xml version="1.0" encoding="utf-8"?>\n<!-- Generated from web/appearance.js; keep in sync with desktop icons. -->\n<vector xmlns:android="http://schemas.android.com/apk/res/android" android:width="24dp" android:height="24dp" android:viewportWidth="24" android:viewportHeight="24">\n${body}\n</vector>\n`);
  console.log(file);
}
