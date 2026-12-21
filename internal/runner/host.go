package runner

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"go/format"
	"os/exec"
	"strings"
	"time"

	"github.com/samyfodil/wazy"
	"github.com/samyfodil/wazy/api"
)

// WASI lacks process spawning. The patched guest delegates code-block tools to Go.
func instantiateHost(ctx context.Context, rt wazy.Runtime) error {
	host := rt.NewHostModuleBuilder("rumdl")
	wazy.HostFunc2(host.NewFunctionBuilder(), checkToolExists).Export("check_tool_exists")
	wazy.HostFunc11(host.NewFunctionBuilder(), executeTool).Export("execute_tool")
	if _, err := host.Instantiate(ctx); err != nil {
		return fmt.Errorf("instantiate rumdl host: %w", err)
	}
	return nil
}

func checkToolExists(_ context.Context, mod api.Module, ptr, length uint32) uint32 {
	if toolExists(string(readBytes(mod, ptr, length))) {
		return 1
	}
	return 0
}

func executeTool(ctx context.Context, mod api.Module, namePtr, nameLen, argsPtr, argsLen, stdinPtr, stdinLen uint32, timeoutMs uint64, outStdoutPtr, outStdoutLen, outStderrPtr, outStderrLen uint32) int32 {
	name := string(readBytes(mod, namePtr, nameLen))
	args := decodeArgs(readBytes(mod, argsPtr, argsLen))
	stdin := bytes.Clone(readBytes(mod, stdinPtr, stdinLen))
	stdout, stderr, code := runTool(ctx, name, args, stdin, timeoutMs)
	// rumdl works with LF internally and restores the document's line endings
	// after inserting code blocks. Some formatters emit CRLF on Windows.
	if bytes.Contains(stdout, []byte("\r\n")) {
		stdout = bytes.ReplaceAll(stdout, []byte("\r\n"), []byte("\n"))
	}
	writeOutput(ctx, mod, stdout, outStdoutPtr, outStdoutLen)
	writeOutput(ctx, mod, stderr, outStderrPtr, outStderrLen)
	return int32(code)
}

func readBytes(mod api.Module, ptr, length uint32) []byte {
	b, ok := mod.Memory().Read(ptr, length)
	if !ok {
		panic("rumdl: invalid buffer")
	}
	return b
}

// The calling instance owns the allocator and frees the returned buffers.
func writeOutput(ctx context.Context, mod api.Module, data []byte, outPtr, outLen uint32) {
	var ptr uint32
	if len(data) != 0 {
		res, err := mod.ExportedFunction("rumdl_wasm_alloc").Call(ctx, uint64(len(data)))
		if err != nil {
			panic(err)
		}
		ptr = api.DecodeU32(res[0])
		if ptr == 0 || !mod.Memory().Write(ptr, data) {
			panic("rumdl: cannot write tool output")
		}
	}
	if !mod.Memory().WriteUint32Le(outPtr, ptr) || !mod.Memory().WriteUint32Le(outLen, uint32(len(data))) {
		panic("rumdl: invalid output parameters")
	}
}

// Tools we recognize to execute with `go run` to avoid user installation.
var goRunTools = map[string]string{
	"prettier":   "github.com/wasilibs/go-prettier/v3/cmd/prettier@" + verGoPrettier,
	"shellcheck": "github.com/wasilibs/go-shellcheck/cmd/shellcheck@" + verGoShellcheck,
	"goimports":  "golang.org/x/tools/cmd/goimports@" + verGoTools,
	"shfmt":      "mvdan.cc/sh/v3/cmd/shfmt@" + verShfmt,
	"yamlfmt":    "github.com/google/yamlfmt/cmd/yamlfmt@" + verYamlfmt,
}

// toolExists reports whether a tool can be run.
func toolExists(name string) bool {
	name = normalizeToolName(name)
	if name == "gofmt" {
		return true
	}
	if _, ok := goRunTools[name]; ok {
		_, err := exec.LookPath("go")
		return err == nil
	}
	_, err := exec.LookPath(name)
	return err == nil
}

// runTool runs a tool over stdin, returning its stdout, stderr, and exit code.
func runTool(ctx context.Context, name string, args []string, stdin []byte, timeoutMs uint64) (stdout, stderr []byte, exitCode int) {
	name = normalizeToolName(name)
	if name == "gofmt" {
		// We can always run this in-process.
		out, err := format.Source(stdin)
		if err != nil {
			return nil, []byte(err.Error()), 1
		}
		return out, nil, 0
	}

	if timeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond) //nolint:gosec // timeout fits
		defer cancel()
	}

	var cmd *exec.Cmd
	if spec, ok := goRunTools[name]; ok {
		cmd = exec.CommandContext(ctx, "go", append([]string{"run", spec}, args...)...)
	} else {
		cmd = exec.CommandContext(ctx, name, args...)
	}
	cmd.Stdin = bytes.NewReader(stdin)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			// Failed to start (e.g. not found): surface the error as stderr.
			return nil, []byte(err.Error()), 1
		}
	}
	if _, ok := goRunTools[name]; ok {
		errBuf = *bytes.NewBuffer(stripGoRunBootstrapStderr(errBuf.Bytes()))
	}
	return outBuf.Bytes(), errBuf.Bytes(), code
}

func normalizeToolName(name string) string {
	base, _, ok := strings.Cut(name, ":")
	if !ok {
		return name
	}
	if _, ok := goRunTools[base]; ok {
		return base
	}
	return name
}

// decodeArgs parses the length-prefixed argument buffer produced by the guest:
// each argument is a little-endian u32 length followed by that many bytes.
func decodeArgs(buf []byte) []string {
	var args []string
	for len(buf) >= 4 {
		n := binary.LittleEndian.Uint32(buf)
		buf = buf[4:]
		if uint32(len(buf)) < n {
			break
		}
		args = append(args, string(buf[:n]))
		buf = buf[n:]
	}
	return args
}

func stripGoRunBootstrapStderr(stderr []byte) []byte {
	if len(stderr) == 0 {
		return nil
	}

	var filtered bytes.Buffer
	for _, line := range bytes.SplitAfter(stderr, []byte("\n")) {
		trimmed := bytes.TrimRight(line, "\r\n")
		if bytes.HasPrefix(trimmed, []byte("go: downloading ")) {
			continue
		}
		filtered.Write(line)
	}

	return bytes.TrimLeft(filtered.Bytes(), "\r\n")
}
