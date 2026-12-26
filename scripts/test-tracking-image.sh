#!/bin/sh
# Run inside the disposable worker container via make test-tracking-image.
set -eu
cd "$(mktemp -d)"

# Match the synthetic motion used by TestTrackingFullVideoIntegration,
# encoded as HEVC like the DWARF recordings.
for scene in moving quiet; do
    filter=null
    if [ "$scene" = moving ]; then
        filter="geq=lum='if(between(X,10+3*N,29+3*N)*between(Y,40,59),235,16)':cb=128:cr=128"
    fi
    ffmpeg -nostdin -loglevel error -f lavfi -i color=black:s=160x120:r=10 \
        -vf "$filter" -frames:v 30 -c:v libx265 -x265-params pools=none:frame-threads=1:log-level=error "$scene.mp4"
    tracking-worker -mode file -input "$scene.mp4" -output "$scene" -full-video=true >/dev/null
    set -- "$scene"/session-*
    [ "$#" -eq 1 ]
    grep -q '"frames":30[,}]' "$1/event.json"
    if [ "$scene" = moving ]; then
        test -s "$1/tracking.json"
        video=$(ffprobe -v error -select_streams v:0 -count_frames \
            -show_entries stream=codec_name,nb_read_frames -of csv=p=0 "$1/tracked.mp4")
        [ "$video" = h264,30 ]
    else
        grep -q '"no_tracks":true' "$1/event.json"
        test ! -e "$1/tracked.mp4"
    fi
    echo "$scene: passed"
done
