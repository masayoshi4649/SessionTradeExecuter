"""研究の確定済み入口・価格原行・期待約定を別々に取り出す。通常のビルド・テストはPythonを使わない。"""
import argparse
import gzip
import json
from pathlib import Path
import runpy

import numpy as np

DTYPE = [("time","<i4"),("line","<i4"),("bid","<i4"),("ask","<i4"),("width","<i2"),
         ("main","i1"),("fallback","i1"),("normal","i1"),("cancel","i1")]
FIELDS = ("request_line","entry_line","entry_price","entry_time","side","status","exit_line","exit_price",
          "exit_time","width","net","origin")


def compact(rows: np.ndarray, end: float) -> np.ndarray:
    """
    機能：同一気配の繰り返しを省き、価格変化、通知行とその直後・次秒の気配を残す。
    引数：rows（np.ndarray）は場の全原行、end（float）は終了時計。
    返り値：np.ndarray。金融結果を参照せずに選んだ行を元の順序で返す。
    """
    normal = np.flatnonzero(rows["normal"])
    times = rows["time"][normal]
    changes = np.r_[True,(np.diff(rows["bid"][normal])!=0) | (np.diff(rows["ask"][normal])!=0)]
    notice = np.flatnonzero((rows["main"]!=0) | (rows["fallback"]!=0) | (rows["cancel"]!=0))
    selected = np.unique(np.r_[normal[changes],notice])
    next_row = normal[np.searchsorted(normal,selected,side="right").clip(0,len(normal)-1)]
    next_second = normal[np.searchsorted(times,rows["time"][selected]+1).clip(0,len(normal)-1)]
    closing = normal[np.searchsorted(times,end-959).clip(0,len(normal)-1)]
    return rows[np.unique(np.r_[selected,next_row,next_second,closing])]


def main() -> None:
    """
    機能：試行228の正本と試行219の板索引・199_02入口から、日別の逐次再生用データを作る。
    引数：CLIの研究（Path）は研究リポジトリ、出力（Path）は生成先、代表のみ（bool）は2日の抽出。
    返り値：None。二進入力をgzip、照合する期待取引を別のJSONで書き出す。
    """
    parser = argparse.ArgumentParser()
    parser.add_argument("--研究",required=True,type=Path)
    parser.add_argument("--出力",required=True,type=Path)
    parser.add_argument("--代表のみ",action="store_true")
    args = parser.parse_args()
    root,out = args.研究.resolve(),args.出力
    engine = runpy.run_path(str(next((root/"study").glob("00219*/口座再生.py"))))
    source = engine["SOURCE"]
    reference = json.loads((root/"work/228入口/口座元帳.json").read_bytes())
    dates = {"2026-10-08_Day","2026-10-14_Day"} if args.代表のみ else set(reference["対象場"])
    book = reference["口座再生"]["E0RC20"]
    out.mkdir(parents=True,exist_ok=True)
    ready = set()
    # ----------------------------------------
    for folder,archive,member,manifest in source["parts"]():
        scenes,arrays,*_ = source["inputs"](folder,archive,member)
        metadata = {s["session"]:s for s in source["read"](manifest)["scenes"]}
        for i,scene in enumerate(scenes):
            day = scene["session"]
            if day not in dates or day in ready:
                continue
            index = engine["FINANCE"]["load_scene"](manifest.parent,metadata[day])
            rows = np.zeros(len(index.rows),dtype=DTYPE)
            for dest,src in (("time","time"),("line","source_line"),("bid","bid"),("ask","ask"),("normal","normal")):
                rows[dest] = np.nan_to_num(index.rows[src])
            chosen = {k:v[arrays["scene"]==i] for k,v in arrays.items()}
            ids = chosen["index"]
            widths = np.where(chosen["branches"]==0,chosen["mw"],chosen["fw"])
            rows["main"][ids] = np.where(widths>0,chosen["core"],0)
            rows["width"][ids] = widths
            rows["fallback"][ids] = chosen["technical"]
            cancelled = (chosen["q1_index"]<0) & (chosen["finish_index"]>=0) & (chosen["finish_index"]<len(rows))
            rows["cancel"][chosen["finish_index"][cancelled]] = 1
            if args.代表のみ:
                rows = compact(rows,scene["end"])
            (out/(day+".bin.gz")).write_bytes(gzip.compress(rows.tobytes(),compresslevel=6,mtime=0))
            trades = [{k:t[k] for k in FIELDS} for t in book if t["scene"]==day]
            expected = {"start":scene["start"],"end":scene["end"],"trades":trades}
            (out/(day+".json")).write_text(json.dumps(expected,indent=2)+"\n",encoding="utf8")
            ready.add(day)
    assert ready==dates


if __name__=="__main__":
    main()
