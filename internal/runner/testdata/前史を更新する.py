"""日経ラージの過去場から同梱する確定5分足を生成する。原板は銘柄識別にだけ使う。"""
import argparse
import csv
import datetime as dt
import gzip
import json
from pathlib import Path


def main() -> None:
    """
    機能：指定した最終場までの5分足と限月を、再現可能なgzipに保存する。
    引数：CLIの原板（Path）はNK225の場別フォルダの親、最終場（str）は開始日と昼夜、出力（Path）は保存先。
    返り値：None。対象場数と足数を表示する。
    """
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("原板",type=Path)
    parser.add_argument("最終場")
    parser.add_argument("出力",type=Path)
    args = parser.parse_args()
    scenes = []
    zone = dt.timezone(dt.timedelta(hours=9))
    for directory in sorted(args.原板.iterdir()):
        if not directory.is_dir() or directory.name > args.最終場:
            continue
        date, _, kind = directory.name.partition("_")
        if kind not in ("Day","Night"):
            continue
        day = dt.date.fromisoformat(date)
        start = dt.datetime.combine(day,dt.time(8,45) if kind=="Day" else dt.time(17),zone)
        end = start + dt.timedelta(hours=7 if kind=="Day" else 13)
        with gzip.open(directory/"book.jsonl.gz","rt",encoding="utf8") as stream:
            symbol = json.loads(stream.readline())["Symbol"]
        bars = []
        with (directory/"candle_5min.csv").open(encoding="utf-8-sig",newline="") as stream:
            for r in csv.DictReader(stream):
                when = dt.datetime.fromisoformat(r["time"])
                if r["closed"].lower()=="true" and start<=when<end:
                    bars.append({"time":when.isoformat(),**{key:float(r[key]) for key in ("open","high","low","close","volume")},
                                 "volumeComplete":r["volume_complete"].lower()=="true","closed":True})
        scenes.append(dict(Session=directory.name,Contract=symbol,Start=start.isoformat(),End=end.isoformat(),Bars=bars))
    if not scenes or scenes[-1]["Session"]!=args.最終場:
        raise ValueError("指定した最終場がありません")
    # ----------------------------------------
    output = json.dumps(scenes,ensure_ascii=False,separators=(",",":"),allow_nan=False).encode()
    args.出力.write_bytes(gzip.compress(output,mtime=0))
    print("場数",len(scenes),"5分足",sum(len(s["Bars"]) for s in scenes))


if __name__=="__main__":
    main()
