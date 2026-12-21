// Build time only; no JS dependency in the backend or stdio relay.
import {readFileSync, writeFileSync} from 'node:fs';
import {stripTypeScriptTypes} from 'node:module';
const src = readFileSync(new URL('../../resources/extensions/control.ts', import.meta.url), 'utf8');
const start = src.indexOf('const object ='), end = src.indexOf('\n};', src.indexOf('const tools:'));
if (start < 0 || end < start) throw Error('Pi tool catalog missing');
const tools = new Function(stripTypeScriptTypes(src.slice(start,end+3))+';return tools;')();
// Define each role once. Never expose new Pi tools to either role by default.
const roles = {
  team_list:'leader', delegate_task:'leader', delegate_tasks:'leader', task_result:'shared',
  workflow_list:'leader', workflow_run:'leader', memory_list:'shared', memory_search:'shared', memory_save:'shared',
  memory_forget:'shared', skill_list:'shared', skill_read:'shared', skill_save:'shared', task_history:'shared',
};
// Deep copies: control.ts shares field schemas (e.g. `text`); editing one below must not rename every string field.
const catalog = Object.keys(roles).map(name => JSON.parse(JSON.stringify({name, description:tools[name].description, inputSchema:tools[name].parameters})));
// ACP-only guidance; keep native Pi descriptions and parameters unchanged.
const single = catalog.find(t => t.name === 'delegate_task');
const batch = catalog.find(t => t.name === 'delegate_tasks');
const fields = batch.inputSchema.properties.tasks.items.properties;
const priorDelivery = 'Completed child task IDs of this coordinator root, or completed deliverables from an earlier settled turn in this exact conversation. Never pass pending, failed, or other-conversation task IDs.';
single.description = 'Coordinator only. Submit one ready task now using an exact member ID, a brief and checkable acceptance. Use read_only=true for read-only work; native Antigravity still manages its own permissions. An acceptance receipt means assigned, not complete. Then yield; resumes after delivery.';
batch.description = 'Coordinator only. Submit 1–8 tasks you can scope now in one call with a stable plan_id, exact member IDs and short briefs. Put shared repo/contract facts once in shared_context and declare disjoint relative owned_paths on concurrent write tasks. Use read_only=true for read-only work and review=true to add a review gate. An acceptance receipt means assigned, not complete. Then yield; resumes after delivery.';
batch.inputSchema.properties.summary.description = 'One line describing this batch, separate from the Antigravity toolSummary wrapper field.';
batch.inputSchema.properties.shared_context.description = 'Optional shared facts, design contracts, or repo/build pointers injected once into every task in this batch.';
fields.key.description = 'Unique step key within this batch, e.g. ux_design.';
fields.owned_paths.description = 'Optional relative files or directories this task owns for editing; concurrent tasks cannot overlap owned_paths.';
fields.depends_on.description = 'Keys in this same batch, not task IDs. Example: architecture uses ["ux_design"] if it needs the design delivery; omit if independent.';
fields.dependency_task_ids.description = priorDelivery;
single.inputSchema.properties.dependency_task_ids.description = priorDelivery;
// Do not allow callers to submit a handoff with a model-chosen source or evidence.
delete single.inputSchema.properties.handoff;
// Do not generate a schema the stdlib host cannot enforce. In particular a
// future unbounded object must not silently admit caller identity fields.
function checkSchema(schema) {
  const keys = ['type','properties','required','additionalProperties','items','enum','pattern','description','minItems','maxItems','minLength','maxLength','minimum','maximum'];
  if (!['object','array','integer','string','boolean'].includes(schema.type) || Object.keys(schema).some(k => !keys.includes(k)) || (schema.type === 'object' && schema.additionalProperties !== false)) throw Error('Unsupported coordinator schema: '+JSON.stringify(schema));
  if (schema.enum?.includes('')) throw Error('Gemini cannot accept empty enum values');
  for (const child of Object.values(schema.properties ?? {})) checkSchema(child);
  if (schema.type === 'array') checkSchema(schema.items);
}
catalog.forEach(tool=>checkSchema(tool.inputSchema));
const dest = new URL('./coordinator_tools.json', import.meta.url);
const data = '[\n'+catalog.map(tool => {
  tool._meta = {'antigravity/alwaysLoad': true};
  return '  '+JSON.stringify({role:roles[tool.name], tool});
}).join(',\n')+'\n]\n';
if (process.argv.includes('--check')) {
  if (readFileSync(dest,'utf8') !== data) throw Error('Run go generate ./internal/sshmcp');
} else writeFileSync(dest,data);
