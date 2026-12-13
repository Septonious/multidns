#!/usr/bin/env python3
"""Verify the single ARM64 APK ABI and the packaged JNI boundary."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import zipfile


def check(apk):
    readelf = shutil.which("readelf")
    if not readelf:
        ndk = Path(os.environ.get("ANDROID_NDK_HOME", "/nonexistent"))
        readelf = next(ndk.glob("toolchains/llvm/prebuilt/*/bin/llvm-readelf"), None)
    if not readelf:
        raise RuntimeError("readelf or the Android NDK's llvm-readelf is required")

    with zipfile.ZipFile(apk) as archive, tempfile.TemporaryDirectory() as directory:
        abi = "arm64-v8a"
        abis = {name.split("/")[1] for name in archive.namelist() if name.startswith("lib/") and name.endswith(".so")}
        if abis != {abi}:
            raise RuntimeError(f"expected only {abi}, found {sorted(abis)}")
        for library, required, forbidden in (
            ("gojni", {"Java_go_Seq_init", "Java_mobile_Engine_start"}, set()),
            (
                "hev-socks5-tunnel",
                {"hev_socks5_tunnel_main_from_str", "hev_socks5_tunnel_quit", "__wrap_hev_socks5_session_bind"},
                {"JNI_OnLoad"},
            ),
            (
                "multidns-tun",
                {
                    "Java_org_multidns_app_NativeTunnel_run",
                    "Java_org_multidns_app_NativeTunnel_stop",
                },
                set(),
            ),
        ):
            path = Path(directory) / f"{abi}-{library}.so"
            path.write_bytes(archive.read(f"lib/{abi}/lib{library}.so"))
            header = path.read_bytes()[:20]
            if header[:6] != b"\x7fELF\x02\x01" or int.from_bytes(header[18:20], "little") != 183:
                raise RuntimeError(f"{library} is not a 64-bit AArch64 ELF")
            output = subprocess.check_output(
                [str(readelf), "--dyn-syms", "--wide", str(path)], text=True
            )
            symbols = {
                fields[7].split("@")[0]
                for line in output.splitlines()
                if len(fields := line.split()) >= 8 and fields[6] != "UND"
            }
            if missing := required - symbols:
                raise RuntimeError(f"{abi}/{library}: missing exports {sorted(missing)}")
            if unexpected := forbidden & symbols:
                raise RuntimeError(
                    f"{abi}/{library}: upstream JNI registration must be excluded: "
                    f"{sorted(unexpected)}"
                )
        print(f"PASS {abi}: HEV C API and MultiDNS JNI bridge")


if __name__ == "__main__":
    try:
        check(sys.argv[1])
    except (IndexError, KeyError, OSError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f"Android native verification failed: {error}")
