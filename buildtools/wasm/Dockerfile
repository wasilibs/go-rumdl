FROM rust:1-slim

RUN apt-get update && apt-get install -y binaryen curl git wabt

ADD buildtools/wasm/version.txt version.txt
ADD buildtools/wasm/patch.txt patch.txt

RUN mkdir -p /workspace && curl -L https://github.com/rvben/rumdl/archive/refs/tags/$(cat version.txt | awk '{$1=$1};1').tar.gz | tar -xz --strip-components 1 -C /workspace
WORKDIR /workspace

RUN rustup target add wasm32-wasip1-threads

RUN git apply /patch.txt

# Export chdir to link wasi-libc's cwd-aware path resolution.
ENV RUSTFLAGS="-C link-arg=--export=__wasilibc_cwd -C link-arg=--export=chdir -C link-arg=--export=malloc -C opt-level=s"
ENV CARGO_PROFILE_RELEASE_STRIP=false

SHELL ["/bin/bash", "-c"]

# Let the host join Rayon's workers when the WASI command exits.
COPY buildtools/wasm/rayon.patch /rayon.patch
RUN set -euo pipefail; \
    cargo fetch --locked --target wasm32-wasip1-threads; \
    id=$(cargo pkgid rayon-core); \
    cp -r "$CARGO_HOME"/registry/src/*/"rayon-core-${id##*@}" /rayon-core; \
    git -C /rayon-core apply /rayon.patch

RUN cargo --config 'paths = ["/rayon-core"]' build --locked --release --target wasm32-wasip1-threads --no-default-features --features wasi --bin rumdl
RUN wasm-opt -Os target/wasm32-wasip1-threads/release/rumdl.wasm -o target/rumdl.wasm

# The main module and all worker instances import the same shared memory.
# Match the limits in the Rust binary as they can change between releases.
RUN set -euo pipefail; \
    wasm-objdump -x target/rumdl.wasm | \
    sed -nE 's/.*initial=([0-9]+) max=([0-9]+) shared <- env\.memory$/(module (memory (export "memory") \1 \2 shared))/p' | \
    wat2wasm --enable-threads - -o target/memory.wasm

CMD ["cp", "target/rumdl.wasm", "target/memory.wasm", "/out/"]
