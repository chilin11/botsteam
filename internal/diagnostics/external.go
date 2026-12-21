package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"botsteam/internal/process"
)

// Never search PATH, load a project module, inherit runtime options or set the
// working directory to the project. Only stdin carries the untrusted text.
func interpreter(name string) string {
	dirs := []string{"/usr/bin", "/usr/local/bin"}
	if runtime.GOOS == "darwin" {
		dirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"}
	}
	if runtime.GOOS == "windows" {
		dirs = []string{`C:\Program Files\nodejs`}
		if name == "python3" {
			name = "python"
			dirs = []string{`C:\Program Files\Python314`, `C:\Program Files\Python313`, `C:\Program Files\Python312`}
		}
		name += ".exe"
	}
	for _, dir := range dirs {
		filename := filepath.Join(dir, name)
		if info, err := os.Stat(filename); err == nil && info.Mode().IsRegular() {
			return filename
		}
	}
	return ""
}

const pythonParser = `import json, sys
src = sys.stdin.buffer.read().decode('utf-8')
try:
    compile(src, '<input>', 'exec', dont_inherit=True)
    print('[]')
except SyntaxError as e:
    msg = 'invalid syntax'
    if isinstance(e, IndentationError): msg = 'invalid indentation'
    elif e.msg.startswith('expected '): msg = 'expected delimiter or expression'
    elif e.msg.startswith('unterminated '): msg = 'unterminated literal'
    print(json.dumps([dict(line=e.lineno, column=max(1,e.offset or 1), code='syntax', message=msg)]))`

// Acorn is embedded in Node. The node: prefix forbids package resolution if
// this Node release does not expose the parser. Never evaluate parsed source.
const nodeParser = `const acorn = require('node:internal/deps/acorn/acorn/dist/acorn');
const ext = process.argv[1];
let src = require('node:fs').readFileSync(0,'utf8');
try {
  if (ext.endsWith('ts')) src = require('node:module').stripTypeScriptTypes(src,{sourceUrl:'check.ts'});
  acorn.parse(src,{ecmaVersion:'latest',sourceType:ext.startsWith('.c')?'script':'module',allowReturnOutsideFunction:ext.startsWith('.c')});
  console.log('[]');
} catch (e) {
  if (e.code === 'ERR_UNSUPPORTED_TYPESCRIPT_SYNTAX') process.exit(2);
  let pos = e.loc;
  if (e.code === 'ERR_INVALID_TYPESCRIPT_SYNTAX') {
    const m = /^check\.ts:(\d+)\n(?:\n)?[^\n]*\n([ \t]*)\^/.exec(e.stack);
    if (m) pos = {line:Number(m[1]),column:m[2].length};
  }
  if (!pos || !(e instanceof SyntaxError)) process.exit(1);
  const message = e.message.startsWith('Unterminated') ? 'unterminated literal' :
    e.message.startsWith('Expression expected') ? 'expected expression' : 'unexpected syntax';
  console.log(JSON.stringify([{line:pos.line,column:pos.column+1,code:'syntax',message}]));
}`

func parsePython(ctx context.Context, src string) ([]Issue, string) {
	return external(ctx, src, "python3", "-I", "-S", "-B", "-c", pythonParser)
}
func parseNode(ctx context.Context, ext, src string) ([]Issue, string) {
	return external(ctx, src, "node", "--no-warnings", "--no-addons", "--expose-internals", "-e", nodeParser, ext)
}

type limitedOutput struct {
	strings.Builder
	exceeded bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 4096 {
		b.exceeded = true
		return 0, errors.New("parser output limit")
	}
	return b.Builder.Write(p)
}

func external(ctx context.Context, src, name string, args ...string) ([]Issue, string) {
	bin := interpreter(name)
	if bin == "" {
		return nil, "unavailable"
	}
	if ctx.Err() != nil {
		return nil, "timeout"
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = filepath.Dir(bin)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Stdin = strings.NewReader(src)
	var out limitedOutput
	cmd.Stdout = &out
	supervisor, err := process.Start(cmd)
	if err != nil {
		return nil, "unavailable"
	}
	select {
	case <-ctx.Done():
		supervisor.RequestStop()
	case <-supervisor.Done():
	}
	// Keep the worker slot through group cleanup and stdout drain, even if
	// the caller has already returned on its shared deadline.
	err = supervisor.Wait()
	if ctx.Err() != nil {
		return nil, "timeout"
	}
	if supervisor.CleanupError() != nil {
		return nil, "unavailable"
	}
	if out.exceeded {
		return nil, "limit"
	}
	if err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 2 {
			return nil, "unsupported"
		}
		return nil, "unavailable"
	}
	var list []Issue
	if json.Unmarshal([]byte(out.String()), &list) != nil || list == nil {
		return nil, "unavailable"
	}
	for _, e := range list {
		if e.Line <= 0 || e.Column <= 0 || e.Code != "syntax" || e.Message == "" {
			return nil, "unavailable"
		}
	}
	return list, ""
}
