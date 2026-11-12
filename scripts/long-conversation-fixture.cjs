// Synthetic, non-private data for the opt-in actual-source Chromium acceptance.
const at = n => new Date(Date.UTC(2026, 0, 1, 0, 0, n)).toISOString();
function fixture() {
  const employees = ['leader', 'author', 'reviewer'].map(id => ({id, name:{leader:'Leader',author:'工程师',reviewer:'Reviewer'}[id], role:id === 'author' ? 'backend' : id === 'reviewer' ? 'reviewer' : 'leader', model_id:'fixture-model'}));
  const project = {id:'fixture-project',name:'长对话验收',root_path:'/fixture/project',leader_employee_id:'leader'};
  const tasks = [], events = []; let seq = 0;
  const event = (task, run, type, payload, time) => { const value = {id:++seq,project_id:project.id,task_id:task,run_id:run,type,payload:typeof payload === 'string' ? payload : JSON.stringify(payload),created_at:at(time)}; events.push(value); return value; };
  const task = (id, root, employee, time, extra = {}) => { const value = {id, project_id:project.id,conversation_id:'',channel:'project',parent_id:root,assigned_employee_id:employee,title:id,description:'隔离长对话测试',status:'completed',created_at:at(time),updated_at:at(time+3),...extra};tasks.push(value);return value; };
  const speech = (id, run, text, time, ended = true) => {
    event(id,run,'run_starting',{},time);event(id,run,'text_delta',text,time+1);
    if (ended) event(id,run,'task_completed',{status:'completed',result_summary:text,reply:text},time+2);
  };
  for (let n = 0; n < 7; n++) {
    const time=n*20, root=`old-root-${n}`, child=`old-child-${n}`;
    task(root,'','leader',time);task(child,root,'author',time+2,{result_summary:'较早任务的结论。'});
    speech(root,`old-run-${n}`,'较早一轮的完整 Leader 发言。',time);
    event(root,'','team_plan',{summary:`历史委派 ${n+1}`,tasks:[{key:child,task_id:child,assigned_employee_id:'author',title:'历史实现'}]},time+1);
    speech(child,`old-child-run-${n}`,'历史完整回复。\n'.repeat(20)+`HISTORY_END_${n}`,time+3);
    event(child,`old-child-run-${n}`,'todo_update',{todos:[{content:'历史清单，不占据输入区',status:'completed'}]},time+2);
  }
  task('root','','leader',160,{status:'running',phase:'waiting_children',run_id:'leader-run-4'});
  for(let n=0;n<6;n++) {
    const id=`member-${n}`, time=162+n*8, review=n===4, active=n===5;
    task(id,'root',review?'reviewer':'author',time,{status:active?'running':'completed',kind:review?'review':'task',run_id:`member-run-${n}`,dependency_task_ids:n===5?['member-4']:[],result_summary:review?'CHANGES_REQUESTED\n请修复边界条件。':'已完成任务。'});
    const run=`leader-run-${Math.min(n,4)}`;
    if(n<5)speech('root',run,`第 ${n+1} 段真实调度发言。\n`+'解释上下文。\n'.repeat(6),time-1,false);
    event('root','','team_plan',{summary:n===5?'修复审查发现':`本轮第 ${n+1} 次委派`,tasks:[{key:id,task_id:id,assigned_employee_id:review?'reviewer':'author',title:active?'修复 Reviewer 指出的边界条件':'完成实现与验证',kind:review?'review':'task'}]},time);
    const body=review?'CHANGES_REQUESTED\n请修复边界条件。':`任务 ${n+1} 的完整正文。\n`+'具体实现与检查证据。\n'.repeat(35)+`FULL_END_${n}`;
    speech(id,`member-run-${n}`,body,time+1,!active);
    event(id,`member-run-${n}`,'todo_update',{todos:[{content:'核对实际任务关系',status:'completed'},{content:'完成隔离验收',status:active?'in_progress':'completed'}]},time+1);
    if (active) for(let i=0;i<76;i++) {
      const call={toolCallId:`fixture-call-${i}`,toolName:'read',args:{path:`src/fixture-${i}.js`}};
      event(id,`member-run-${n}`,'tool_execution_start',call,time+3);
      event(id,`member-run-${n}`,'tool_execution_end',{...call,summary:'已读取隔离文件。'},time+3);
    }
  }
  // A second quiet dispatch at the exact same Leader slot tests bounded grouping.
  task('sibling','root','author',165,{result_summary:'同槽位已完成。'});
  event('root','','team_plan',{summary:'同槽位历史委派',tasks:[{key:'sibling',task_id:'sibling',assigned_employee_id:'author',title:'同槽位任务'}]},164);
  speech('sibling','sibling-run','同槽位任务的完整回复。',165);
  task('other-chat','','author',230,{conversation_id:'other',status:'running'});
  const question={id:'question-fixture',project_id:project.id,task_id:'member-5',run_id:'member-run-5',employee_id:'author',conversation_id:'',channel:'project',status:'pending',question:'采用哪一种边界处理？',options:[{label:'保留严格校验'},{label:'允许空输入'}],created_at:at(230)};
  const permissions=[{id:'approval-fixture',project_id:project.id,task_id:'member-5',run_id:'member-run-5',employee_id:'author',status:'pending',capability:'shell',resource:'printf "safe fixture command"\n'+'echo detail\n'.repeat(30)+'COMMAND_END',reason:'核验隔离测试环境，不连接真实服务。'}, {id:'approval-other',project_id:project.id,task_id:'other-chat',employee_id:'author',status:'pending',capability:'shell',resource:'OTHER_CHAT_MUST_NOT_APPEAR'}];
  events.sort((a,b)=>a.created_at.localeCompare(b.created_at)||a.id-b.id).forEach((item,index)=>item.id=index+1);
  return {employees,project,tasks,events,event,question,permissions,at};
}
module.exports = fixture;
