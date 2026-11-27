#!/usr/bin/env python3
"""Import ADSB.lol traces for aircraft present in a TrackFlights recording."""

import argparse
import datetime
import gzip
import io
import json
import os
import re
import sys
import tarfile
import tempfile
from pathlib import Path


MAX_TRACE_BYTES = 16 << 20
TRACE_NAME = re.compile(r"(?:\./)?traces/([0-9a-f]{2})/trace_full_([0-9a-f]{6})\.json(?:\.gz)?")
ICAO = re.compile(r"[0-9a-f]{6}")


def import_traces(stream, wanted, output, day):
    imported = set()
    with tarfile.open(fileobj=stream, mode="r|") as archive:
        for member in archive:
            match = TRACE_NAME.fullmatch(member.name)
            if not match or not member.isfile():
                continue
            suffix, icao = match.groups()
            if icao not in wanted or suffix != icao[-2:] or member.size > MAX_TRACE_BYTES:
                continue
            with archive.extractfile(member) as source:
                data = source.read()
            if data.startswith(b"\x1f\x8b"):
                with gzip.GzipFile(fileobj=io.BytesIO(data)) as source:
                    data = source.read(MAX_TRACE_BYTES + 1)
            if len(data) > MAX_TRACE_BYTES:
                continue
            trace = json.loads(data)
            if (
                str(trace.get("icao", "")).lower() != icao
                or not isinstance(trace.get("trace"), list)
                or datetime.datetime.fromtimestamp(trace["timestamp"], datetime.timezone.utc).date() != day
            ):
                continue
            directory = output / day.isoformat() / suffix
            directory.mkdir(parents=True, exist_ok=True)
            with tempfile.NamedTemporaryFile(dir=directory, delete=False) as temporary:
                temporary.write(data)
                path = Path(temporary.name)
            try:
                os.replace(path, directory / f"trace_full_{icao}.json")
            finally:
                path.unlink(missing_ok=True)
            imported.add(icao)
    return imported


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("date", type=datetime.date.fromisoformat, help="UTC date of the release")
    parser.add_argument("--data-root", type=Path, default=Path(os.environ.get("TRACKFLIGHTS_DATA_ROOT", "data")))
    parser.add_argument("--flights-dir", type=Path, help="recording directory if it differs from DATA_ROOT/flights")
    args = parser.parse_args()
    flights = args.flights_dir or args.data_root / "flights"
    wanted = {
        path.parent.name.lower()
        for path in flights.glob(f"*/{args.date.isoformat()}.jsonl")
        if ICAO.fullmatch(path.parent.name.lower())
    }
    if not wanted:
        parser.error(f"no aircraft recordings found for {args.date} in {flights}")
    imported = import_traces(sys.stdin.buffer, wanted, args.data_root / "flight-history", args.date)
    print(f"Imported {len(imported)} of {len(wanted)} aircraft for {args.date}.")
    if not imported:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
