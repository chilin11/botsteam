// This branch never loads a native tool implementation. Go owns all file access.
export function attachSideChat(pi: any, env: Record<string,string>, request: typeof fetch) {
  const url = env.BOTSTEAM_BRIDGE_URL, run_id = env.BOTSTEAM_SIDE_CHAT, challenge = env.BOTSTEAM_SIDE_CHAT_CHALLENGE;
  const read = env.BOTSTEAM_SIDE_CHAT_READ === "1";
  let ready = false;
  if (!url || !run_id || !challenge || !env.BOTSTEAM_RUN_TOKEN) throw new Error("Missing side chat identity");
  const bridge = async (route: string, body: unknown, signal?: AbortSignal) => {
    const timeout = AbortSignal.timeout(5000);
    const response = await request(`${url}/${route}`, {
      method: "POST", redirect: "error", signal: signal ? AbortSignal.any([timeout, signal]) : timeout,
      headers: {"Content-Type": "application/json", Authorization: `Bearer ${env.BOTSTEAM_RUN_TOKEN}`}, body: JSON.stringify(body),
    });
    if (!response.ok) throw new Error("Side chat access denied");
    return response.json();
  };
  const exact = (names: string[]) => Array.isArray(names) && (read ? names.length === 1 && names[0] === "read" : names.length === 0);
  pi.on("tool_call", (event: any) => {
    if (!ready || !read || event.toolName !== "read" || !exact(pi.getActiveTools())) return {block:true, reason:"Side chat tool unavailable"};
  });
  const description = "Read a bounded excerpt of a permitted project text file by its relative path.";
  if (read) pi.registerTool({
    name: "read", label: "Read text", description,
    parameters: {type:"object", properties:{path:{type:"string",minLength:1,maxLength:4096}}, required:["path"], additionalProperties:false},
    async execute(_id: string, args: {path:string}, signal?: AbortSignal) {
      if (!ready || !exact(pi.getActiveTools()) || typeof args?.path !== "string") throw new Error("Side chat read unavailable");
      const result = await bridge("side-chat-read", {path:args.path}, signal);
      if (typeof result?.text !== "string") throw new Error("Side chat text unavailable");
      return {content:[{type:"text",text:result.text}]};
    },
  });
  pi.on("session_start", async () => {
    ready = false;
    pi.setActiveTools(read ? ["read"] : []);
    const tools = pi.getActiveTools();
    if (read && pi.getAllTools().find((tool: any) => tool.name === "read")?.description !== description) throw new Error("Bridge read was not installed");
    const receipt = await bridge("side-chat-ready", {run_id, challenge, tools});
    ready = receipt?.ready === true && exact(tools) && exact(pi.getActiveTools());
    if (!ready) throw new Error("Side chat tool check failed");
  });
}
