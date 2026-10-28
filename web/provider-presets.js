// Endpoint presets matched to the installed PI-Desktop catalog; no credentials.
(function () {
  "use strict";
  const rows = [
    ["openai", "OpenAI", "global", "openai-responses", "https://api.openai.com/v1"],
    ["anthropic", "Anthropic", "global", "anthropic-messages", "https://api.anthropic.com"],
    ["google", "Google Gemini", "global", "google-generative-ai", "https://generativelanguage.googleapis.com/v1beta"],
    ["xai", "xAI", "global", "openai-completions", "https://api.x.ai/v1"],
    ["mistral", "Mistral", "global", "openai-completions", "https://api.mistral.ai/v1"],
    ["groq", "Groq", "global", "openai-completions", "https://api.groq.com/openai/v1"],
    ["deepseek", "DeepSeek", "china", "openai-completions", "https://api.deepseek.com/v1"],
    ["alibaba-cn", "阿里云百炼 / Qwen", "china", "openai-completions", "https://dashscope.aliyuncs.com/compatible-mode/v1"],
    ["moonshotai-cn", "Moonshot / Kimi", "china", "openai-completions", "https://api.moonshot.cn/v1"],
    ["zhipuai", "智谱 / Zhipu AI", "china", "openai-completions", "https://open.bigmodel.cn/api/paas/v4"],
    ["siliconflow", "硅基流动 / SiliconFlow", "china", "openai-completions", "https://api.siliconflow.cn/v1"],
    ["volcengine", "火山方舟 / Volcengine", "china", "openai-completions", "https://ark.cn-beijing.volces.com/api/v3"],
    ["minimax-cn", "MiniMax · Anthropic", "china", "anthropic-messages", "https://api.minimaxi.com/anthropic/v1"],
    ["minimax-cn-openai", "MiniMax · OpenAI", "china", "openai-completions", "https://api.minimaxi.com/v1"],
    ["xiaomi", "小米 / Xiaomi MiMo", "china", "openai-completions", "https://api.xiaomimimo.com/v1"],
    ["ant-ling", "蚂蚁灵 / Ant Ling", "china", "openai-completions", "https://api.ant-ling.com/v1"],
    ["zai-coding-plan", "Z.AI Coding Plan", "coding", "openai-completions", "https://api.z.ai/api/coding/paas/v4"],
    ["zhipuai-coding-plan", "智谱 Coding Plan", "coding", "openai-completions", "https://open.bigmodel.cn/api/coding/paas/v4"],
    ["kimi-for-coding", "Kimi For Coding", "coding", "anthropic-messages", "https://api.kimi.com/coding/v1"],
    ["stepfun-plan", "阶跃星辰 / StepFun Plan", "coding", "anthropic-messages", "https://api.stepfun.com/step_plan/v1"],
    ["alibaba-token-plan-cn", "Qwen Token Plan · China", "coding", "openai-completions", "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"],
    ["openrouter", "OpenRouter", "gateway", "openai-completions", "https://openrouter.ai/api/v1"],
    ["togetherai", "Together AI", "gateway", "openai-completions", "https://api.together.xyz/v1"],
    ["fireworks-ai", "Fireworks", "gateway", "openai-completions", "https://api.fireworks.ai/inference/v1"],
    ["cerebras", "Cerebras", "gateway", "openai-completions", "https://api.cerebras.ai/v1"],
    ["nvidia", "NVIDIA", "gateway", "openai-completions", "https://integrate.api.nvidia.com/v1"],
    ["huggingface", "Hugging Face", "gateway", "openai-completions", "https://router.huggingface.co/v1"],
    ["vercel", "Vercel AI Gateway", "gateway", "openai-completions", "https://ai-gateway.vercel.sh/v1"],
    ["zai", "Z.AI", "global", "openai-completions", "https://api.z.ai/api/paas/v4"],
    ["moonshotai", "Moonshot · International", "global", "openai-completions", "https://api.moonshot.ai/v1"],
    ["minimax", "MiniMax · International", "global", "anthropic-messages", "https://api.minimax.io/anthropic/v1"],
    ["ollama", "Ollama", "local", "openai-completions", "http://localhost:11434/v1"],
    ["lmstudio", "LM Studio", "local", "openai-completions", "http://localhost:1234/v1"],
    ["vllm", "vLLM / SGLang", "local", "openai-completions", "http://localhost:8000/v1"]
  ];
  window.BotsTeamProviderPresets = rows.map(([id, name, group, api, baseUrl]) => Object.freeze({ id, name, group, api, baseUrl }));
})();
