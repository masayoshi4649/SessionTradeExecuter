"""研究の89場の確定足、45デイの当時気配、独立に保存された199_02の入口正本を対応させる。"""
import argparse
import csv
from datetime import datetime
import gzip
import json
from pathlib import Path
import runpy

import numpy as np


def bars(path: Path) -> list:
    """
    機能：監査用CSVから確定したOHLCVだけを、未知の出来高を区別して読み込む。
    引数：path（Path）は1分又は5分足CSV。
    返り値：list[dict]。公開時計を別途再生するための足開始時刻と数値。
    """
    result = []
    with path.open(encoding="utf-8-sig",newline="") as f:
        for row in csv.DictReader(f):
            if row["closed"]!="true":
                continue
            values = [float(row[k]) if row[k] else 0 for k in ("open","high","low","close","volume")]
            result.append(dict(Time=datetime.fromisoformat(row["time"]).timestamp(),
                               Open=values[0],High=values[1],Low=values[2],Close=values[3],Volume=values[4],
                               VolumeKnown=row["volume_complete"]=="true"))
    return result


def main() -> None:
    """
    機能：足の予測可能な知得原行を先に抽出し、保存済みの純入口の公表を後から結合する。
    引数：CLI 研究（Path）は研究リポジトリ、出力（Path）は圧縮JSONファイル。
    返り値：なし。実板の全量・実約定又は未来の評価列を複製せず、入口の回帰用資料を生成する。
    """
    parser=argparse.ArgumentParser()
    parser.add_argument("--研究",type=Path,required=True)
    parser.add_argument("--出力",type=Path,required=True)
    args=parser.parse_args()
    root=args.研究.resolve()
    engine=runpy.run_path(str(next((root/"study").glob("00219*/口座再生.py"))))
    source=engine["SOURCE"]
    output={}
    for folder,archive,member,manifest in source["parts"]():
        scenes,arrays,*_=source["inputs"](folder,archive,member)
        meta={s["session"]:s for s in source["read"](manifest)["scenes"]}
        for i,s in enumerate(scenes):
            day=s["session"]
            if day in output:
                continue
            raw=root.parent/"JP_OSE_Data/future/NK225"/day
            entry=dict(ID=day,Contract=s["contract"],Start=s["start"],End=s["end"],Five=bars(raw/"candle_5min.csv"))
            output[day]=entry
            if not day.endswith("_Day"):
                continue
            # ----------------------------------------
            records=engine["FINANCE"]["load_scene"](manifest.parent,meta[day]).rows
            grid=np.arange(s["start"],s["end"]+1,60)
            ids=np.unique(np.searchsorted(records["time"],grid))
            subset={k:v[arrays["scene"]==i] for k,v in arrays.items()}
            widths=np.where(subset["branches"]==0,subset["mw"],subset["fw"])
            wanted={line:(int(c),int(t),int(w) if c else 0) for line,c,t,w in
                    zip(subset["line"],subset["core"],subset["technical"],widths,strict=True)}
            entry["One"]=bars(raw/"candle_1min.csv")
            entry["Ticks"]=[]
            for ix in ids[ids<len(records)]:
                r=records[ix]
                q=[float(r[k]) if np.isfinite(r[k]) else 0 for k in ("time","last","bid","ask")]
                expected=wanted.get(r["source_line"])
                entry["Ticks"].append([*q,*(expected or (0,0,0)),int(expected is not None)])
            assert sum(r[-1] for r in entry["Ticks"])==len(wanted),day
    plan=[entry for _,entry in sorted(output.items())]
    assert len(plan)==89 and sum("Ticks" in entry for entry in plan)==45
    args.出力.parent.mkdir(exist_ok=True,parents=True)
    args.出力.write_bytes(gzip.compress(json.dumps(plan,separators=(",",":"),allow_nan=False).encode(),mtime=0))


if __name__=="__main__":
    main()
