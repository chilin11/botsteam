# Image generation and editing / 图像生成与编辑

Use this skill when the user asks to generate or edit a raster image, illustration, photo, banner, poster, icon or project visual asset. Prefer code-native SVG/CSS when the request is specifically for editable vector/UI code.

## Tool

Call `GenerateImages` with a clear `prompt`. The application uses **Settings → Image generation** to select the provider, image model and API; it does not replace your chat model. Never ask for API keys in chat, read private provider files, build a shell/HTTP workaround, or invent an image result.

Image thinking/complexity also comes only from Settings → Image generation. Never reuse the chat model's reasoning effort, add a thinking argument to `GenerateImages`, or call a provider-native image workaround. Supported GPT Image Sunburst/Flare models use `low`, `medium`, or `high` complexity, never chat `xhigh`; Gemini uses only its model-specific levels. Provider default omits the parameter. The application validates and sends the saved image setting separately.

- Describe the subject, composition, style, colors, required text and intended use. Preserve the user's requested details; do not add unrelated content.
- `reference_images` (optional, up to 4; total <=20 MiB): project-relative PNG/JPEG/WebP paths, or `image:<image_ID>` returned by a previous call in this conversation. Existing generated images can be edited without a working directory. Never use a remote URL as a reference. Project-file references require a local project directory and the role's file tools.
- `output_path` (optional): a **new** local project-relative image file, such as `assets/hero.png`. Leave empty for chat-only generation. File-write permission applies. Existing files are never overwritten. The actual returned format must match the extension.
- Each call produces one image. Use multiple calls only when the user requests multiple images, not as automatic retries or hidden variants.

The real image appears in chat with open/download controls. The tool returns its durable `image_id`, URL, MIME, size, actual provider/model and image content for inspection. A private original is kept even without a project directory; an optional project-save failure does not invalidate the generated image. Report `save_error` honestly and do not generate again to repair a file save.

## Missing setup and errors

If the default image model is not configured, use `ask_user` to offer to wait while the user selects a saved provider/model in Settings → Image generation, or to continue without generating. No passwords or keys in questions. Saving configuration does not test model access or spend generation credits.

OpenAI-compatible providers must expose Images `/images/generations` and `/images/edits` and return `b64_json`; Gemini uses native `generateContent` with image output. A chat-only subscription/provider does not automatically provide image API access. URL-only image responses and custom OAuth/auth commands are not supported by this tool.

Generation requests may be billed even after timeout or connection failure. **Never automatically retry a failed/uncertain image call**, switch models/providers or repeatedly probe access. Explain the real failure and ask the user whether to make a new request if needed. Never claim a saved file or successful image when the tool did not produce one.
