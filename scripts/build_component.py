#!/usr/bin/env python3
"""Build a toolkit-compatible compressed component part.

Usage:
    python3 build_component.py <binary> <output.part>

The output is a deterministic USTAR tar (mtime=0, mode 700) compressed with
xz/LZMA2 preset 9|EXTREME and dict_size=1MiB. Prints the archive id (SHA256 of
the compressed part) and byte sizes needed by restore_body.sh / installed.json.
"""
import hashlib
import io
import lzma
import sys
import tarfile
from pathlib import Path

src, dst = Path(sys.argv[1]), Path(sys.argv[2])
data = src.read_bytes()

buf = io.BytesIO()
with tarfile.open(fileobj=buf, mode="w", format=tarfile.USTAR_FORMAT) as tf:
    info = tarfile.TarInfo(src.name)
    info.size = len(data)
    info.mtime = 0
    info.mode = 0o700
    info.uid = info.gid = 0
    info.uname = info.gname = ""
    info.type = tarfile.REGTYPE
    tf.addfile(info, io.BytesIO(data))
tar_bytes = buf.getvalue()

part = lzma.compress(
    tar_bytes,
    format=lzma.FORMAT_XZ,
    filters=[{"id": lzma.FILTER_LZMA2, "preset": 9 | lzma.PRESET_EXTREME, "dict_size": 1 << 20}],
)
dst.write_bytes(part)

print("binary_bytes =", len(data))
print("tar_bytes    =", len(tar_bytes))
print("part_bytes   =", len(part))
print("archive_id   =", hashlib.sha256(part).hexdigest())
print("binary_sha256=", hashlib.sha256(data).hexdigest())
