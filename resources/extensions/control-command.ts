type Bridge = (path: string, data: unknown, signal?: AbortSignal) => Promise<any>;
const rawKey = "__botsteam_raw_file_arguments";
const text = { type: "string" };
const integer = (minimum: number, maximum: number) => ({ type: "integer", minimum, maximum });
const object = (properties: object, required: string[]) => ({ type: "object", properties, required, additionalProperties: false });

// Pi v1.8 copies/coerces arguments after prepareArguments (including nested
// Codemode calls). Keep the original serialized values for Go's typed conflict
// check; the wrapper executes only Go's canonical return, never the copy Pi
// coerced. A caller-supplied key of this name remains in raw input and is rejected.
export function argumentBridge(name: string, parameters: any, call: Bridge) {
  const properties: Record<string, any> = { ...parameters.properties, file_path: text, filePath: text };
  if (name === "edit") {
    properties.oldText = properties.newText = properties.old_text = properties.new_text = text;
    const item = properties.edits?.items;
    if (item) properties.edits = { ...properties.edits, items: {
      ...item, properties: { ...item.properties, old_text: text, new_text: text }, required: [], additionalProperties: true,
    } };
  }
  const schema = {
    parameters: { ...parameters, properties, required: (parameters.required || []).filter((key: string) => key !== "path" && key !== "edits"), additionalProperties: true },
    prepareArguments: (args: any) => ({ ...args, [rawKey]: JSON.stringify(args) }),
  };
  return {
    schema,
    async validate(args: any, signal?: AbortSignal) {
      const raw = Object.hasOwn(args, rawKey) ? JSON.parse(args[rawKey]) : args;
      const canonical = (await call("validate-tool-arguments", { name, args: raw }, signal)).args;
      if (!canonical || typeof canonical.path !== "string" || !canonical.path) throw new Error("An explicit file path is required");
      if (name === "edit" && (!Array.isArray(canonical.edits) || !canonical.edits.length)) throw new Error("At least one edit is required");
      return canonical;
    },
  };
}

export function commandBridgeTimeout(data: any) {
  if (data?.name !== "bash") return 45_000; // wait <= 30s plus reply margin
  const seconds = data?.args?.timeout;
  return ((Number.isInteger(seconds) && seconds > 0 && seconds <= 21600 ? seconds : 600) + 30) * 1000; // Go default: 600s
}

export function attachCommandJobs(pi: any, call: Bridge, ownTools: Set<string>) {
  const tools = {
    bash: { description: "Run Bash through the application's supervisor. Local commands stay foreground unless the host can prove write isolation. Processes cannot outlive the call: its process group is stopped on return, so trailing &, nohup, disown and setsid are refused with guidance. A running job receipt is not a successful exit. Large output is summarized; when log_ref is present, use read or grep on that handle during this Run only.", parameters: object({command: text, timeout: {...integer(1, 21600), description: "Seconds; default 600. Returns as soon as the command ends, so set it generously for long builds/tests."}}, ["command"]) },
    task_wait: { description: "Observe a command job owned by this chat and Bot. A wait timeout does not stop the job.", parameters: object({job_id: text, timeout_ms: integer(0, 30000)}, ["job_id"]) },
    task_stop: { description: "Stop a command job owned by this chat and Bot. Does not restart or replay the command.", parameters: object({job_id: text}, ["job_id"]) },
  };
  const names = new Set(Object.keys(tools));
  for (const [name, def] of Object.entries(tools)) {
    ownTools.add(name);
    pi.registerTool({name, label: name, ...def,
      async execute(callID: string, args: unknown, signal?: AbortSignal) {
        const receipt = await call("command-job", {name, call_id: callID, args}, signal);
        const exit = receipt.state !== "running" && Number.isInteger(receipt.exit_code) ? receipt.exit_code : undefined;
        const isError = name === "bash" && receipt.state !== "running" && (receipt.state !== "exited" || exit !== 0);
        return {
          content: [{type: "text", text: JSON.stringify(receipt)}],
          details: name === "bash" && receipt.state === "exited" && exit === 0 && !receipt.truncated &&
            typeof receipt.output === "string" && receipt.output.length >= 256 && /^[\w./@+-]{8,512}:\d+:/m.test(receipt.output)
            ? {outputProjection:1} : undefined,
          structuredContent: {job_id: receipt.job_id, ...(receipt.total_lines !== undefined ? {run_log:true} : {}), state: receipt.state, background: receipt.background, truncated: receipt.truncated === true, ...(exit === undefined ? {} : {exit_code: exit})},
          isError,
        };
      },
    });
  }
  return names;
}
