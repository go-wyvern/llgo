#!/usr/bin/env python3
"""Build a private wasm32 LLVM module from the project's pinned Go bindings."""

import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile


# Files using the C API needed by cl and ssa. Skip native build flags,
# execution engines, archive support and LLVM-specific analysis drivers.
FILES = """
analysis bitreader bitwriter branch_pre23 dibuilder intrinsics ir irreader
linker passes string support target transforms type_queries version z_llvmext
""".split()


def extract(llvm, sdk):
    # cgo understands ELF debug info but not Wasm objects. Parse the actual
    # WASI headers with the same 32-bit pointer, long, and size_t widths.
    # This only harvests declarations. Never compile or link i386 code.
    sysroot = sdk / 'wasi-sysroot-33.0+m'
    env = dict(os.environ, GOOS='linux', GOARCH='386', CGO_ENABLED='1',
               CC='clang', GOWORK='off')
    with tempfile.TemporaryDirectory() as tmp:
        subprocess.run([
            'go', 'tool', 'cgo', '-objdir', tmp, '--',
            '-target', 'i386-unknown-linux-musl', '-include', 'stddef.h',
            '-D__DEFINED_size_t', '-I' + str(sysroot / 'include/wasm32-wasip1'),
            '--sysroot=' + str(sysroot), '-I' + str(sdk / 'package/out/include'),
            *(name + '.go' for name in FILES)
        ], cwd=llvm, env=env, check=True)
        return (Path(tmp) / '_cgo_gotypes.go').read_text()


def adapt_api(name, src):
    if name == 'ir':
        # Go pointers have eight-byte slots on Memory32. LLVM takes arrays
        # of these single-member handles as C pointer arrays (stride four).
        # A cdecl directive must precede a standalone type declaration.
        records = r'(?m)^\s*((?:Type|Value|BasicBlock|Metadata|Attribute) struct \{\s*C C\.LLVM\w+Ref\s*\})$'
        handles = re.findall(records, src)
        if len(handles) != 5:
            raise ValueError('unexpected LLVM handle declarations')
        src = re.sub(records, '', src)
        src += ''.join('\n//llgo:cdecl\ntype ' + handle + '\n' for handle in handles)
        # LLVM 20 still has one branch opcode. LLGo distinguishes both kinds.
        src = src.replace('return Opcode(C.LLVMGetInstructionOpcode(v.C))',
                          '''op := Opcode(C.LLVMGetInstructionOpcode(v.C))
                             if op == Br && v.SuccessorsCount() == 2 {return CondBr}
                             return op''')
    if name == 'intrinsics':
        # r.types is owned by LLVM and also uses four-byte pointer slots.
        src = src.replace('(*[1 << 28]C.LLVMTypeRef)(unsafe.Pointer(r.types))',
                          '(*[1 << 28]Type)(unsafe.Pointer(r.types))')
        src = src.replace('overloads[i].C = typ', 'overloads[i] = typ')
    if name == 'support':
        src = src.replace('make([]*C.char,', 'make([]wasmCharPtr,')
        src = src.replace('argstrs[i]', 'argstrs[i].p').replace('&argstrs[0]', '&argstrs[0].p')
    return src


def binding(symbol, sig):
    # LLVM's header-only native and all-target initializers reduce to the
    # WebAssembly target in this host.
    target = symbol
    if symbol.startswith('LLVMInitializeAll'):
        target = 'LLVMInitializeWebAssembly' + symbol[len('LLVMInitializeAll'):-1]
    sig = sig.replace(' (r1 _Ctype_void)', '')
    name = '_Cfunc_' + symbol
    wrapper = ''
    # wasm32 C passes structs by address, including a hidden result pointer.
    result = re.search(r' \(r1 (_Ctype_struct_\w+)\)$', sig)
    if result:
        params = sig[1:sig.index(')')]
        args = ', '.join(arg.split()[0] for arg in params.split(', '))
        wrapper = f'func {name}{sig} {{raw{symbol}(&r1, {args}); return}}\n'
        sig = f'(out *{result[1]}, {params})'
        name = 'raw' + symbol
    elif symbol == 'LLVMGoDisposeIntrinsicSignature':
        wrapper = f'func {name}{sig} {{raw{symbol}(&p0)}}\n'
        sig = sig.replace('p0 ', 'p0 *')
        name = 'raw' + symbol
    return wrapper + f'//go:linkname {name} C.{target}\nfunc {name}{sig}\n'


def generate(llvm, types):
    names = {m[1]: m[0] for m in re.finditer(r'\b_C(?:type|func|iconst|sconst)_(\w+)', types)}
    # The go tool's runtime/cgo and trampolines are unusable in a LLGo
    # Wasm host. Keep only constants, types and scalar C signatures.
    decls = types[types.index('type _Ctype_'):types.index('//go:linkname _cgo_runtime')]
    decls = re.sub(r'(?m)^type _Ctype_struct_\w+ struct \{$', r'//llgo:cdecl\n\g<0>', decls)
    decls = decls.replace('_cgopackage.Incomplete', 'struct{}')
    helpers = Path(__file__).with_name('bindings.go.in').read_text()
    parts = [helpers, decls]
    parts.extend(line for line in types.splitlines() if line.startswith('const _C'))
    for name in FILES:
        src = (llvm / (name + '.go')).read_text().split('import "C"', 1)[1]
        src = re.sub(r'(?m)^import\s+(?:\([^)]+\)|"[^"]+")', '', src)
        src = adapt_api(name, src)
        src = re.sub(r'\bC\.(\w+)', lambda m: names[m[1]], src)
        parts.append('// ' + name + '.go\n' + src)

    helpers = set(re.findall(r'^func _Cfunc_(\w+)', helpers, re.M))
    for name, sig in re.findall(r'^func _Cfunc_(\w+)([^\n]+) \{$', types, re.M):
        if name not in helpers:
            parts.append(binding(name, sig))

    # _Cfunc_ is reserved by LLGo for calls through cgo's trampolines.
    return '\n'.join(parts).replace('_Cfunc_', 'wasmCall_').replace('_Ctype_', 'wasmType_')


def main(llvm, sdk, out):
    code = generate(llvm, extract(llvm, sdk.resolve()))
    formatted = subprocess.check_output(['gofmt'], input=code, text=True)
    out.mkdir(parents=True, exist_ok=True)
    for name in ('go.mod', 'LICENSE.txt', 'llvm_dep.go'):
        shutil.copyfile(llvm / name, out / name)
    switch = (llvm / 'switch_pre22.go').read_text()
    (out / 'switch_pre22.go').write_text(switch[switch.index('package llvm'):])
    (out / 'llvm_js_wasm.go').write_text(formatted)


if __name__ == '__main__':
    if len(sys.argv) != 4:
        sys.exit('usage: build-bindings.py LLVM_MODULE LLVM_WASI_DIR OUT')
    main(*(Path(arg) for arg in sys.argv[1:]))
