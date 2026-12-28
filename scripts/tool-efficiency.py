#!/usr/bin/env python3
"""Read-only project tool measurements. No arguments or result contents are printed."""
import argparse
from collections import defaultdict
from contextlib import closing
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import re
import sqlite3
from statistics import median


DB = Path.home() / 'Library/Application Support/BotsTeam/botsteam.db'
TOOLS = ('read', 'read_batch', 'code_context', 'read_symbol', 'code_query', 'git_inspect', 'tool_search',
         'test_impact', 'edit', 'write', 'apply_patch', 'web_fetch', 'bash', 'task_wait', 'task_result')


def timestamp(stamp):
    # Go's SQLite timestamps omit trailing fractional zeroes; macOS Python 3.9 expects 3 or 6 digits.
    head, dot, tail = stamp.partition('.')
    if dot:
        fraction = tail.split('+')[0].split('-')[0].rstrip('Z')
        stamp = head + '.' + fraction[:6].ljust(6, '0') + tail[len(fraction):]
    return datetime.fromisoformat(stamp.replace('Z', '+00:00'))


def shell_candidate(command):
    # Classify only the visible command shape. Never execute it or report its arguments.
    if not isinstance(command, str) or not command or re.search(r'[;&|<>`$\r\n…]', command):
        return None
    words = command.split()
    if not words or any(word.startswith(('/', '~', '..')) for word in words[1:]):
        return None
    if words[0] in ('rg', 'grep') and '--pre' not in command:
        return 'grep'
    if words[0] == 'git' and len(words) >= 2 and words[1] in ('status', 'log', 'branch'):
        if words[1] != 'branch' or words[2:] == ['--show-current']:
            return 'git_inspect'
    if words[0] == 'cat' and len(words) > 2 and all(not word.startswith('-') for word in words[1:]):
        return 'read_batch'
    return None


def observe_cache(totals, previous, run, event):
    protocol = event.get('protocol')
    tokens = event.get('tokens')
    call = event.get('call')
    if not run or protocol not in ('openai-responses', 'openai-completions', 'anthropic-messages') or type(call) is not int:
        previous.pop(run, None)
        return
    prior = previous.get(run)
    system, tools = event.get('system_sha256'), event.get('tools_sha256')
    previous[run] = (call, protocol, system, tools)
    if event.get('settled') is not True or not isinstance(tokens, dict):
        return
    values = [tokens.get(k) for k in ('input', 'cacheRead', 'cacheWrite')]
    if any(type(v) is not int or v < 0 for v in values) or not sum(values):
        return
    if call == 1:
        group = '首轮'
    elif not prior or prior[:2] != (call - 1, protocol) or not tools or not prior[3]:
        group = '不可比较'
    elif not system or not prior[2]:
        group = '仅工具可比：稳定' if tools == prior[3] else '仅工具可比：变化'
    elif system != prior[2]:
        group = '系统声明变化'
    elif tools != prior[3]:
        group = '工具声明变化'
    else:
        group = '声明稳定'
    row = totals[(protocol, group)]
    row['calls'] += 1
    row['total'] += sum(values)
    row['read'] += values[1]
    row['zero'] += values[1] == 0


def measurements(conn, project, since, exclude):
    query = '''SELECT e.run_id,e.task_id,t.parent_id,e.type,e.created_at,
                      CASE WHEN e.type!='task_completed' THEN e.payload END FROM tasks t
               JOIN events e ON e.task_id=t.id
               WHERE t.project_id=? AND e.type IN ('tool_execution_start','tool_execution_end','assistant_message_start','model_observation','task_completed')
                 AND e.created_at>=? ORDER BY e.id'''
    pending, samples = {}, defaultdict(list)
    all_tasks = set()
    candidates = defaultdict(int)
    turns, last_search = {}, set()
    checks, read_ends, open_reads = defaultdict(list), defaultdict(list), defaultdict(set)
    member_files, delivered_files, shared_files = defaultdict(set), defaultdict(set), defaultdict(set)
    coordinator_files, before_member = defaultdict(set), {}
    read_tools = {'read', 'read_batch', 'grep', 'find', 'ls', 'code_context', 'code_query', 'git_inspect', 'test_impact'}
    test_shape = re.compile(r'(?:^|\s)(?:go\s+(?:test|vet)|node\s+--test|(?:npm|pnpm|yarn)\s+(?:run\s+)?test|pytest|cargo\s+test)\b')
    stats = defaultdict(int)
    patch_failures = defaultdict(int)
    cache, previous = defaultdict(lambda: defaultdict(int)), {}
    patch_codes = {'invalid_patch', 'invalid_expected_versions', 'version_mismatch', 'context_not_found',
                   'ambiguous_context', 'path_conflict', 'invalid_path', 'patch_limit', 'invalid_text',
                   'snapshot_required', 'conflict', 'invalid_arguments', 'permission_denied', 'timeout', 'cancelled'}

    def finish_turn(run):
        turn = turns.get(run, ())
        open_reads.pop(run, None)
        ends = read_ends.pop(run, [])
        for start, end in checks.pop(run, []):
            stats['slow_checks'] += 1
            stats['slow_alone'] += len(turn) == 1
            stats['slow_read'] += any(start < at < end for at in ends)
        names = {name for name, _ in turn}
        reads = [path for name, path in turn if name == 'read']
        stats['read'] += bool(reads)
        stats['multi'] += len(reads) >= 2
        stats['paths'] += len(set(filter(None, reads))) >= 2
        stats['search'] += 'tool_search' in names
        stats['after_search'] += run in last_search and bool(names & {'read_batch', 'code_context'})
        last_search.discard(run)
        if names == {'tool_search'}:
            stats['only_search'] += 1
            last_search.add(run)

    for run, task, parent, kind, stamp, payload in conn.execute(query, (project, since)):
        if task in exclude or parent in exclude:
            continue
        if kind == 'task_completed':
            if parent:
                paths = member_files.pop((task, run), set())
                shared_files[parent].update(delivered_files[parent] & paths)
                delivered_files[parent].update(paths)
            continue
        if kind == 'assistant_message_start':
            if run:
                finish_turn(run)
                turns[run] = []
            continue
        event = json.loads(payload)
        if not isinstance(event, dict):
            continue
        if kind == 'model_observation':
            saved = event.get('delivery_saved_bytes')
            if run and event.get('call') == 1 and event.get('settled') is True and type(saved) is int and 0 < saved <= 32 << 20:
                stats['delivery_first'] += 1
                stats['delivery_bytes'] += saved
            observe_cache(cache, previous, run, event)
            continue
        name, call = event.get('toolName'), event.get('toolCallId')
        args = event.get('args') or {}
        operation = args.get('operation') if isinstance(args, dict) else None
        if kind == 'tool_execution_start' and run in turns and call and '/' not in call:
            if parent and (task, run) not in before_member:
                before_member[task, run] = coordinator_files[parent].copy()
            path = args.get('path') if name == 'read' and isinstance(args, dict) else None
            turns[run].append((name, path if isinstance(path, str) else None))
            if name in read_tools:
                open_reads[run].add((call, name))
        if kind == 'tool_execution_end' and (call, name) in open_reads.get(run, ()):
            open_reads[run].remove((call, name))
            read_ends[run].append(timestamp(stamp))
        if kind == 'tool_execution_end':
            all_tasks.add(task)
        if name not in TOOLS:
            continue
        key = (run, call, name)
        if kind == 'tool_execution_start':
            if run and call:
                command = args.get('command') if name == 'bash' and isinstance(args, dict) else None
                candidate = shell_candidate(command)
                check = isinstance(command, str) and test_shape.search(command) and '/' not in call and run in turns
                file = args.get('path') if name == 'read' and isinstance(args, dict) else None
                pending[key] = (timestamp(stamp), operation, candidate, turns[run] if check else None, file)
            continue
        start, op, candidate, check_turn, file = pending.pop(key, (None, None, None, None, None))
        if candidate:
            candidates[candidate] += 1
        if name == 'code_query' and (op or operation) == 'read_symbol':
            name = 'read_symbol'
        ms = (timestamp(stamp) - start).total_seconds() * 1000 if start else None
        if check_turn is not None and check_turn is turns.get(run) and ms >= 5000:
            checks[run].append((start, timestamp(stamp)))
        status = 'ok'
        if event.get('outcomeUnconfirmed') or event.get('patchStatus') == 'unknown':
            status = 'unknown'
        elif event.get('isError') or event.get('patchStatus') == 'rejected':
            status = 'error'
        elif event.get('resultIncomplete') or event.get('patchStatus') == 'partial':
            status = 'partial'
        if name in ('read', 'read_batch') and start and '/' not in call and status == 'ok':
            paths = [file] if name == 'read' else [item.get('path') for item in event.get('toolItems') or []
                                                  if isinstance(item, dict) and item.get('status') == 'ok']
            paths = {p for p in paths if isinstance(p, str) and p and ':' not in p and '[bounded]' not in p}
            if parent:
                member_files[task, run].update(paths)
                prior = before_member.get((task, run))
                if prior and paths & prior:
                    stats['member_known'] += 1
                    stats['member_batch'] += name == 'read_batch'
                    prior.clear()
            else:
                coordinator_files[task].update(paths)
                if task in delivered_files:
                    overlap = paths & delivered_files[task]
                    stats['leader_paths'] += len(paths)
                    stats['leader_overlap'] += len(overlap)
                    stats['leader_multi'] += len(overlap) >= 2
        if name == 'apply_patch' and status == 'error':
            code = event.get('patchErrorCode') or event.get('errorCode')
            patch_failures[code if code in patch_codes else 'unclassified'] += 1
            if code == 'version_mismatch' and event.get('recheckSuggested') is True:
                stats['recheck_suggested'] += 1
        if name == 'read_batch' and status == 'ok' and event.get('recheckMatched') is True:
            stats['recheck_matched'] += 1
        if name in ('read', 'read_batch') and status == 'ok' and event.get('readConflict') is True:
            stats['read_conflict'] += 1
        if name in ('edit', 'write', 'apply_patch') and status == 'ok' and event.get('impactSuggested') is True:
            stats['impact_suggested'] += 1
        counters = {k: event[k] for k in ('batchItems', 'batchComplete', 'summaryBytesOmitted', 'poolReused', 'reusableEvidenceShown') if k in event}
        samples[name].append((task, status, ms if ms is not None and ms >= 0 else None, counters))
    print('有工具结束记录的任务数:', len(all_tasks), ' 窗口内未配对的开始记录:', len(pending))
    print('工具               调用  成功  部分  失败  未确认   成功率   任务覆盖率   成功耗时中位数(ms)')
    for name in TOOLS:
        rows = samples[name]
        counts = [sum(status == k for _, status, _, _ in rows) for k in ('ok', 'partial', 'error', 'unknown')]
        times = [ms for _, status, ms, _ in rows if status == 'ok' and ms is not None]
        rate = f'{counts[0]/len(rows):.1%}' if rows else '—'
        coverage = f'{len({row[0] for row in rows})/len(all_tasks):.1%}' if all_tasks else '—'
        duration = f'{median(times):.1f}' if times else '—'
        print(f'{name:17} {len(rows):4} ' + ' '.join(f'{n:5}' for n in counts) + f' {rate:>9} {coverage:>10} {duration:>12}')
    if cache:
        print('已结算请求的缓存读取占输入比（按 Token 加权，不是请求命中率；声明稳定不保证历史前缀相同）')
        for (protocol, group), row in sorted(cache.items()):
            print(f"{protocol} {group}: {row['calls']} 次，零缓存 {row['zero']} 次，"
                  f"{row['read']:,}/{row['total']:,} = {row['read']/row['total']:.2%}，非缓存读 {row['total']-row['read']:,}")
    if stats['delivery_first']:
        print(f"已结算首请求中复用上游交付: {stats['delivery_first']} 次，净减少用户消息正文 {stats['delivery_bytes']:,} 字节（不计历史重放，不是计费 Token）")
    print('同一主任务下多份完成交付读过的相同路径数（按任务去重）:', sum(map(len, shared_files.values())))
    print('成员首次调用前主任务已读、成员随后也读取同路径的 Run / 首次重合使用批读（非建议采纳率）:',
          stats['member_known'], stats['member_batch'])
    print('成员完成后主任务读回路径 / 与成员同路径 / 一次批读命中多个同路径的次数（不代表重复调查或采纳）:',
          stats['leader_paths'], stats['leader_overlap'], stats['leader_multi'])
    print('写入回执附带测试建议（不代表执行或通过）:', stats['impact_suggested'])
    print('补丁失败分类:', ' '.join(f'{key}={count}' for key, count in sorted(patch_failures.items())) or '无样本')
    print('版本冲突附带批读建议 / 后续精确匹配并完整读回（非修复成功数）:', stats['recheck_suggested'], stats['recheck_matched'])
    print('读取时提示队友占用或负责（不代表避免了冲突）:', stats['read_conflict'])
    for run in turns:
        finish_turn(run)
    print('单轮直接 read：有读取 / 多次读取 / 多路径:', stats['read'], stats['multi'], stats['paths'])
    print('疑似测试或检查 ≥5 秒 / 单独调用 / 等待期间同轮有只读工具返回（含审批，非节省时长）:',
          stats['slow_checks'], stats['slow_alone'], stats['slow_read'])
    print('含 tool_search / 仅 tool_search / 仅搜索后下一轮调用 read_batch 或 code_context:',
          stats['search'], stats['only_search'], stats['after_search'])
    print('按 Run 内 assistant_message_start 分组，仅统计有边界的开始事件，排除带 / 的嵌套调用；同轮合并不等于减少模型往返。')
    print('Bash 单命令候选（只按可见形式粗分，不代表可直接替换或已节省）:',
          ' '.join(f'{name}={candidates[name]}' for name in ('grep', 'git_inspect', 'read_batch')))
    events = [data for rows in samples.values() for _, _, _, data in rows]
    summaries = [e['summaryBytesOmitted'] for e in events if 'summaryBytesOmitted' in e]
    pool = [e['poolReused'] for e in events if 'poolReused' in e]
    print('完整命令日志摘要减少的正文 UTF-8 字节:', sum(summaries) if summaries else '无样本')
    print('语言服务热复用/有标记的调用:', f'{sum(pool)}/{len(pool)}' if pool else '无样本')
    print('返回了可复用验证证据的调用数（非已采纳次数）:', sum(bool(e.get('reusableEvidenceShown')) for e in events))
    for name in ('read_batch', 'web_fetch'):
        batches = [(ms, e['batchItems']) for _, status, ms, e in samples[name]
                   if status == 'ok' and e.get('batchItems', 0) > 1 and e.get('batchComplete') == e['batchItems']]
        if not batches:
            print(name, '无完整多项批次样本')
            continue
        print(name, '按每项一次计，合并的调用数:', sum(n-1 for _, n in batches))
        base = 'read' if name == 'read_batch' else name
        singles = [ms for _, status, ms, e in samples[base] if status == 'ok' and ms is not None
                   and (base == 'read' or e.get('batchItems') == 1)]
        timed = [(ms,n) for ms,n in batches if ms is not None]
        if len(singles) >= 5 and timed:
            delta = sum(median(singles)*n-ms for ms,n in timed)
            print(f'  相对同项目单项中位数串行基线预估节省 {delta:.1f} ms（{len(timed)} 批，负值表示更慢；非端到端提速）')
        else:
            print('  无耗时或单项基线不足 5 次，不估算节省时间')
    print('按结束事件统计；耗时包含排队与审批。历史记录无新字段时，只能判断工具层成功与否。')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--db', type=Path, default=DB)
    parser.add_argument('--project', help='Project ID; default: this repository')
    period = parser.add_mutually_exclusive_group()
    period.add_argument('--hours', type=int, default=24)
    period.add_argument('--since', type=datetime.fromisoformat, help='ISO timestamp with UTC offset')
    parser.add_argument('--exclude-task', action='append', default=[])
    args = parser.parse_args()
    if not 1 <= args.hours <= 8760 or (args.since and args.since.tzinfo is None):
        parser.error('use --hours 1..8760 or --since with an explicit timezone')
    since = args.since or datetime.now(timezone.utc) - timedelta(hours=args.hours)
    with closing(sqlite3.connect(args.db.resolve().as_uri() + '?mode=ro', uri=True)) as db:
        db.execute('PRAGMA query_only=ON')
        project = args.project
        if not project:
            matches = db.execute('SELECT id FROM projects WHERE root_path=?', (str(Path(__file__).resolve().parents[1]),)).fetchall()
            if len(matches) != 1:
                parser.error('provide --project with one project ID')
            project = matches[0][0]
        measurements(db, project, since.astimezone(timezone.utc).strftime('%Y-%m-%d %H:%M:%S.%f'), set(args.exclude_task))


if __name__ == '__main__':
    main()
