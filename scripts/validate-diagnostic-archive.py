#!/usr/bin/env python3
"""Offline schema 2 and 3 diagnostic archive integrity checks; never opens sockets."""
import argparse
import json
import math
import zipfile

MEMBERS = {"manifest.json", "timeline.jsonl", "final.json", "summary.txt"}
COUNTERS = ("queries", "replies", "timeouts", "dns_errors", "invalid_replies",
            "socket_errors", "uploaded", "downloaded", "network_changes", "retries")
MAX_MEMBER = 32 * 1024 * 1024


def require(condition, message):
    if not condition:
        raise ValueError(message)


def validate(path):
    with zipfile.ZipFile(path) as archive:
        entries = archive.infolist()
        require(len(entries) == len(MEMBERS) and
                {e.filename for e in entries} == MEMBERS, "unexpected ZIP members")
        require(all(e.file_size <= MAX_MEMBER for e in entries), "member too large")
        manifest = json.loads(archive.read("manifest.json"))
        final = json.loads(archive.read("final.json"))
        samples = [json.loads(line) for line in
                   archive.read("timeline.jsonl").splitlines() if line.strip()]
        archive.read("summary.txt").decode("utf-8")
    require(manifest["schema_version"] in (2, 3), "unsupported schema")
    require(len(samples) == manifest["timeline_samples"], "sample count mismatch")
    version = manifest["transport_version"]
    previous_time = -1
    previous_session = -1
    previous = {}
    snapshots = []
    for row in samples:
        stamp = row["t_ms"]
        require(type(stamp) is int and stamp >= 0 and stamp > previous_time,
                "invalid or non-increasing timestamp")
        previous_time = stamp
        snapshots.append(row["snapshot"])
    snapshots.append(final)
    for snapshot in snapshots:
        require(snapshot["transport_version"] == version, "version mismatch")
        elapsed = snapshot["session_seconds"]
        require(type(elapsed) in (int, float) and math.isfinite(elapsed)
                and elapsed >= 0 and elapsed >= previous_session,
                "invalid or decreasing session duration")
        previous_session = elapsed
        for key in COUNTERS:
            value = snapshot[key]
            require(type(value) is int and value >= 0, "invalid counter: " + key)
            require(value >= previous.get(key, 0), "counter decreased: " + key)
            previous[key] = value
    require(manifest["session_seconds"] == final["session_seconds"],
            "manifest/final session duration mismatch")
    return len(samples)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archives", nargs="+")
    args = parser.parse_args()
    failed = False
    for index, path in enumerate(args.archives, 1):
        try:
            print(f"archive {index}: PASS ({validate(path)} samples)")
        except ValueError as exc:
            # JSON parsing exceptions can include input fragments; never echo them.
            message = str(exc) if type(exc) is ValueError else "invalid JSON or text"
            print(f"archive {index}: FAIL ({message})")
            failed = True
        except (OSError, KeyError, TypeError, OverflowError, RuntimeError,
                zipfile.BadZipFile):
            print(f"archive {index}: FAIL (unreadable archive or invalid schema)")
            failed = True
    return int(failed)


if __name__ == "__main__":
    raise SystemExit(main())
