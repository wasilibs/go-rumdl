# go-rumdl

go-rumdl packages [rumdl][1] as a Go command. It embeds the WebAssembly binary and runs it
with [wazy][2], a pure Go Wasm runtime. You can use `go install` or `go run` without
installing Rust or a separate Wasm runtime.

## Installation

Precompiled binaries are available in the [releases](https://github.com/wasilibs/go-rumdl/releases).
Alternatively, install rumdl using `go install`.

```bash
go install github.com/wasilibs/go-rumdl/cmd/rumdl@latest
```

To avoid installation entirely, it can be convenient to use `go run`

```bash
go run github.com/wasilibs/go-rumdl/cmd/rumdl@latest .
```

[1]: https://github.com/rvben/rumdl
[2]: https://github.com/samyfodil/wazy
