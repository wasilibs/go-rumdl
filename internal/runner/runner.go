package runner

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/samyfodil/wazy"
	"github.com/samyfodil/wazy/api"
	"github.com/samyfodil/wazy/experimental"
	"github.com/samyfodil/wazy/imports/wasi_snapshot_preview1"
	"github.com/samyfodil/wazy/sys"
	"github.com/wasilibs/wazero-helpers/allocator"

	"github.com/wasilibs/go-rumdl/internal/wasm"
)

var errSetCwd = errors.New("cannot set guest cwd")

func Run(name string, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer, cwd string) int {
	ctx := context.Background()
	ctx = api.WithMemoryAllocator(ctx, newNonMoving())

	rtCfg := wazy.NewRuntimeConfig().
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesThreads)
	uc, err := os.UserCacheDir()
	if err == nil {
		cache, err := wazy.NewCompilationCacheWithDir(filepath.Join(uc, "com.github.wasilibs"))
		if err == nil {
			defer func() { _ = cache.Close(ctx) }()
			rtCfg = rtCfg.WithCompilationCache(cache)
		}
	}
	rt := wazy.NewRuntimeWithConfig(ctx, rtCfg)
	defer func() { _ = rt.Close(ctx) }()

	code, err := rt.CompileModule(ctx, wasm.Rumdl)
	if err != nil {
		return exitCode(name, stderr, err)
	}

	wasi_snapshot_preview1.MustInstantiate(ctx, rt)

	if _, err := rt.InstantiateWithConfig(ctx, wasm.Memory, wazy.NewModuleConfig().WithName("env")); err != nil {
		return exitCode(name, stderr, err)
	}

	if err := instantiateHost(ctx, rt); err != nil {
		return exitCode(name, stderr, err)
	}

	args = append([]string{name}, args...)

	cwdAbs, err := filepath.Abs(cwd)
	if err != nil {
		return exitCode(name, stderr, err)
	}
	// Match getcwd even when the caller supplied a symlink such as /var on macOS.
	cwdAbs, err = filepath.EvalSymlinks(cwdAbs)
	if err != nil {
		return exitCode(name, stderr, err)
	}

	// Mount the root so ../ and absolute paths work even when cwd is nested.
	root, guestCwd := guestPaths(cwdAbs)
	fsCfg := wazy.NewFSConfig().WithDirMount(root, "/")
	if vol := filepath.VolumeName(cwdAbs); vol != "" {
		fsCfg = fsCfg.WithDirMount(root, "/"+filepath.ToSlash(vol))
	}

	cfg := wazy.NewModuleConfig().
		WithSysNanosleep().
		WithSysNanotime().
		WithSysWalltime().
		WithStderr(stderr).
		WithStdout(stdout).
		WithStdin(stdin).
		WithRandSource(rand.Reader).
		WithArgs(args...).
		WithFSConfig(fsCfg)
	for _, env := range os.Environ() {
		k, v, _ := strings.Cut(env, "=")
		cfg = cfg.WithEnv(k, v)
	}

	// Rayon's exit hook releases its worker pool. Join the workers before
	// closing their WASI file descriptors and shared memory.
	var workers sync.WaitGroup
	defer workers.Wait()

	var nextTID atomic.Uint32
	wasi := rt.NewHostModuleBuilder("wasi")
	wazy.HostFunc1(wasi.NewFunctionBuilder(), func(ctx context.Context, _ api.Module, startArg uint32) uint32 {
		child, err := rt.InstantiateModule(ctx, code, cfg.
			WithStartFunctions().
			WithName(""))
		if err != nil {
			panic(err)
		}
		tid := nextTID.Add(1)
		workers.Go(func() {
			defer func() { _ = child.Close(ctx) }()
			start := child.ExportedFunction("wasi_thread_start")
			if _, err := start.Call(ctx, uint64(tid), uint64(startArg)); err != nil {
				_, _ = fmt.Fprintf(stderr, "wasi_thread_start (tid %d): %v\n", tid, err)
			}
		})
		return tid
	}).Export("thread-spawn")
	if _, err := wasi.Instantiate(ctx); err != nil {
		return exitCode(name, stderr, err)
	}

	// Set the working directory before running _start.
	mod, err := rt.InstantiateModule(ctx, code, cfg.WithStartFunctions())
	if err != nil {
		return exitCode(name, stderr, err)
	}
	if err := setGuestCwd(ctx, mod, guestCwd); err != nil {
		return exitCode(name, stderr, err)
	}
	_, err = mod.ExportedFunction("_start").Call(ctx)
	return exitCode(name, stderr, err)
}

// Adapt the helper's wazero LinearMemory return type to wazy's interface.
func newNonMoving() api.MemoryAllocator {
	mem := allocator.NewNonMoving()
	return api.MemoryAllocatorFunc(func(capacity, limit uint64) api.LinearMemory {
		return mem.Allocate(capacity, limit)
	})
}

func guestPaths(cwd string) (root, guest string) {
	vol := filepath.VolumeName(cwd)
	root = vol + string(filepath.Separator)
	guest = filepath.ToSlash(cwd)
	if !strings.HasPrefix(guest, "/") {
		guest = "/" + guest
	}
	return root, guest
}

func setGuestCwd(ctx context.Context, mod api.Module, cwd string) error {
	buf := append([]byte(cwd), 0)
	res, err := mod.ExportedFunction("malloc").Call(ctx, uint64(len(buf)))
	if err != nil {
		return fmt.Errorf("allocate cwd: %w", err)
	}
	ptr := api.DecodeU32(res[0])
	// The exported global holds the address of wasi-libc's char * variable.
	addr := api.DecodeU32(mod.ExportedGlobal("__wasilibc_cwd").Get())
	if ptr == 0 || !mod.Memory().Write(ptr, buf) || !mod.Memory().WriteUint32Le(addr, ptr) {
		return errSetCwd
	}
	return nil
}

func exitCode(name string, stderr io.Writer, err error) int {
	if err == nil {
		return 0
	}
	var sErr *sys.ExitError
	if errors.As(err, &sErr) {
		return int(sErr.ExitCode())
	}
	_, _ = fmt.Fprintf(stderr, "%s: %v\n", name, err)
	return 1
}
