package wasm

import _ "embed"

//go:embed rumdl.wasm
var Rumdl []byte

//go:embed memory.wasm
var Memory []byte
