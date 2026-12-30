"""Bind reviewed whitebox projections to single-image requests and compare their outputs."""
import argparse
from pathlib import Path
import subprocess
import tempfile

from harness import parse, require, write
import joint
from order_review import read_file
import whitebox as wb
from whitebox_gallery import _KINDS


def scope(rooms, count):
    require(type(count) is int and count>=len(rooms)>0 and len(rooms)==len(set(rooms))
            and all(r.isascii() and r.isalnum() for r in rooms), "invalid selection or count")


def eligible(row):
    require(row["mode"] in ("single","joint") and row["context_ok"] and row["joint_ok"]
            and not row["unresolved_edges"], "room needs full spatial confirmation")


def guidance(row, shot, style):
    by_part = {p["part"]:p for p in row["points"] if p["part"]}
    camera = shot["camera"]
    ids = [t["index"] for t in shot["quality"]["targets"]]
    require(ids and len(ids)==len(set(ids)) and all(i in by_part for i in ids),"invalid subjects")
    subjects = [by_part[i]["kind"] for i in ids]
    parts = [by_part[i]["component"] for i in ids]
    visible = "、".join(_KINDS.get(s,s) for s in subjects)
    prompt = (
        "将这张建筑白模透视图原位深化成一张真实、精致、可居住的住宅室内摄影作品。只输出一张横幅 4:3 满幅照片。"
        f"空间为{row['label']}。镜头高 {camera['Eye'][2]:.2f} 米，水平视场角 {camera['FOV']:g} 度。"
        "以输入图的投影为准，严格保持这一帧的取景、画幅、消失点、俯仰和透视。直接在既有体块表面赋予真实材质、光影和精细工艺，"
        "保留原有墙角、柱、隔断厚度、窗框四角、门洞位置、柜体轮廓、固定设备、家具数量和遮挡顺序。"
        "原图只露出局部的物件继续局部入镜，保持前景和透过开口看到的邻室。不得移动、镜像、缩放、补全画外物件或增删门窗。"
        f"本镜需忠实呈现的可见物件包括{visible}。白模中所有其他已有物件也要保留。"
        f"统一设计要求为{style}。"
        "有窗时窗外可见柔焦树影。使用真实的材质纹理、自然的反射和细腻的接触阴影。保留可见台面和器物边界，"
        "少量日常软装点缀，避免遮住结构。不要线稿、白模痕迹、拼图、文字、标尺、水印或人物。")
    return prompt,subjects,parts


def freeze(source, rooms, count, style, out):
    scope(rooms,count)
    require(isinstance(style,str) and 0<len(style.strip())<=1500,"supply one shared style")
    require(not out.exists() and not out.is_symlink(),"new output directory required")
    manifest = parse(read_file(source/"manifest.json"))
    data = read_file(source/"report.json")
    report = parse(data)
    require(report["version"]=="joint-v1" and report["policy"]==wb.POLICY and
            manifest["report.json"]==wb.sha(data),"different whitebox review")
    rows = wb.index(report["rows"])
    floors = {rid:f for f in report["floors"] for rid in f["rooms"]}
    require(set(rooms)<=rows.keys(),"unknown room")
    entries = []
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        jobs = Path(tmp)/"jobs"
        jobs.mkdir(mode=0o700)
        for rid in rooms:
            row = rows[rid]
            eligible(row)
            require(joint.audit(row),"unverified composition")
            for i,g in enumerate(row["joint"],1):
                for j,shot in enumerate(g["shots"],1):
                    joint.check_source(floors[rid],rid,shot)
                    key = f"{rid}-V{i}-J{j}"
                    name = key+".png"
                    require(name==shot["name"],"wrong camera asset")
                    image,size = wb.page_data(source/name,manifest[name])
                    require(size==[wb.POLICY["width"],wb.POLICY["height"]],"wrong camera resolution")
                    prompt,subjects,parts = guidance(row,shot,style)
                    (jobs/name).write_bytes(image)
                    job = jobs/(key+".json")
                    write(job,dict(id=key,prompt=prompt,whitebox=name,whitebox_sha256=wb.sha(image)))
                    entries.append(dict(id=key,room=rid,label=row["label"],subjects=subjects,parts=parts,
                        camera=shot["camera"],source=shot["source"],portal=shot.get("portal"),
                        whitebox_sha256=wb.sha(image),job_sha256=wb.sha(job.read_bytes())))
        require(len(entries)==count,"unexpected number of requested drawings")
        write(jobs/"batch.json",dict(version="whitebox-draw-v1",review_sha256=wb.sha(data),
              count=count,style=style,rows=entries))
        jobs.rename(out)
    return wb.sha(read_file(out/"batch.json"))


def jobs(folder, digest):
    raw = read_file(folder/"batch.json")
    require(wb.sha(raw)==digest,"batch changed")
    batch = parse(raw)
    rows = batch["rows"]
    require(batch["version"]=="whitebox-draw-v1" and batch["count"]==len(wb.index(rows)), "bad batch")
    result = []
    for r in rows:
        key = r["id"]
        require(key.isascii() and key.replace("-","").isalnum() and r["room"].isascii()
                and r["room"].isalnum() and key.startswith(r["room"]+"-V"),"invalid shot id")
        data = read_file(folder/(key+".json"))
        job = parse(data)
        require(job["id"]==key and job["whitebox"]==key+".png" and wb.sha(data)==r["job_sha256"] and
                wb.sha(read_file(folder/job["whitebox"]))==job["whitebox_sha256"]==r["whitebox_sha256"],
                "shot or reference changed")
        result.append((r,job))
    return result


def confirmed(folder,row,receipt):
    require(receipt["state"]=="generated" and all(row[k]==receipt[k] for k in (
        "id","job_sha256","whitebox_sha256")), "unconfirmed or different job")
    require(receipt["file"] in [row["id"]+"-result."+ext for ext in ("png","jpg","webp")],
            "unexpected result name")
    image = folder/receipt["file"]
    require(wb.sha(read_file(image))==receipt["output_sha256"], "result changed")
    return image


def verify_project(source,batch,receipt,pdf):
    report = read_file(source/"report.json")
    require(wb.sha(report)==batch["review_sha256"] and wb.sha(read_file(pdf))==receipt["input_sha256"],
            "wrong whitebox report or source PDF")
    selected = {r["room"] for r in batch["rows"]}
    with tempfile.TemporaryDirectory() as tmp:
        for floor in parse(report)["floors"]:
            overlap = selected.intersection(floor["rooms"])
            if not overlap:
                continue
            key = floor["id"]
            require(key.isascii() and key.isalnum() and floor["page"]==key+".png","invalid plan")
            n = int(key.rsplit("P",1)[-1])
            require(n in receipt["pages"] and n>0,"missing reference page")
            dest = Path(tmp)/key
            subprocess.run(["pdftoppm","-singlefile","-png","-scale-to",str(max(floor["size"])),
                            "-f",str(n),"-l",str(n),str(pdf.resolve()),str(dest)],check=True,timeout=60)
            require(read_file(dest.with_suffix(".png"))==read_file(source/floor["page"]),
                    "historical page differs from whitebox source")
            selected.difference_update(overlap)
    require(not selected,"unbound floor")


def spec(folder,digest,case,old,source):
    from codex_image import verify
    frozen = jobs(folder,digest)
    receipt = parse(read_file(case/"receipt.json"))
    batch = parse(read_file(folder/"batch.json"))
    verify_project(source,batch,receipt,case/"input.pdf")
    historic = wb.index(receipt["targets"],"ID")
    threads = set()
    items = []
    for row,job in frozen:
        rid = row["room"]
        original = old/(rid+".png")
        require(historic[rid]["Label"]==row["label"] and
                wb.sha(read_file(original))==historic[rid]["SHA256"],"old render mismatch")
        current = parse(read_file(folder/(row["id"]+"-receipt.json")))
        image = confirmed(folder,row,current)
        if current.get("engine")=="codex-imagegen":
            verify(folder,row,current)
            require(current["thread"] not in threads,"reused generation session")
            threads.add(current["thread"])
        items.append(dict(id=row["id"],room=rid,subjects=row["subjects"],parts=row["parts"],
                          white=folder/job["whitebox"],old=original,new=image))
    return items


def native(folder,digest,shot):
    from codex_image import generate
    requests = [(row,job) for row,job in jobs(folder,digest) if row["id"]==shot]
    require(len(requests)==1,"shot not in approved batch")
    return generate(folder,*requests[0])


def compare(items,tool):
    results = []
    for item in items:
        cmd = [str(tool.resolve())]
        for field in ("white","old","new"):
            cmd.extend(["-"+field,str(item[field].resolve())])
        q = parse(subprocess.run(cmd,capture_output=True,check=True,timeout=90).stdout)
        require(q["samples"]>0 and all(0<=q[k]<=1 for k in ("before","after","before_chance","after_chance")),
                "no comparable contours")
        results.append(dict(id=item["id"],room=item["room"],**q))
    return results


def main():
    import shot_audit
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="cmd", required=True)
    frozen = commands.add_parser("freeze")
    frozen.add_argument("source",type=Path)
    frozen.add_argument("out",type=Path)
    frozen.add_argument("--rooms",nargs="+",required=True)
    frozen.add_argument("--count",type=int,required=True)
    frozen.add_argument("--style",required=True)
    for task in ("precheck","codex","blind","contours","score"):
        cmd = commands.add_parser(task)
        cmd.add_argument("folder",type=Path)
        cmd.add_argument("digest")
        if task=="codex":
            cmd.add_argument("--execute-shot",required=True)
        elif task=="precheck":
            cmd.add_argument("adapter",type=Path)
        else:
            for key in ("case","old","source"):
                cmd.add_argument(key,type=Path)
            if task!="contours":
                cmd.add_argument("blind",type=Path)
            if task!="blind":
                cmd.add_argument("projection",type=Path)
                cmd.add_argument("out",type=Path)
    args = parser.parse_args()
    if args.cmd=="freeze":
        print(freeze(args.source,args.rooms,args.count,args.style,args.out))
    elif args.cmd=="precheck":
        for row,job in jobs(args.folder,args.digest):
            result = parse(subprocess.run([str(args.adapter.resolve()),"-job",str(args.folder/(row["id"]+".json"))],
                           capture_output=True,check=True,timeout=30).stdout)
            require(result["state"]=="dry_run" and result["job_sha256"]==row["job_sha256"]
                    and result["whitebox_sha256"]==row["whitebox_sha256"]
                    and result["prompt_sha256"]==wb.sha(job["prompt"].encode()),"adapter mismatch")
            print(wb.encode(result).decode())
    elif args.cmd=="codex":
        print(wb.encode(native(args.folder,args.digest,args.execute_shot)).decode())
    else:
        items = spec(args.folder,args.digest,args.case,args.old,args.source)
        if args.cmd=="blind":
            shot_audit.prepare(items,args.blind)
            return
        inputs = {s["id"]:{k:wb.sha(read_file(s[k])) for k in ("white","old","new")} for s in items}
        result = compare(items,args.projection)
        report = shot_audit.score(items,args.blind) if args.cmd=="score" else dict(version="contours-v1")
        report["projection"] = result
        report["input_sha256"] = wb.sha(read_file(args.case/"input.pdf"))
        report["prior_sha256"] = wb.sha(read_file(args.case/"receipt.json"))
        report["batch_sha256"] = args.digest
        report["engines"] = {i["id"]:parse(read_file(args.folder/(i["id"]+"-receipt.json"))).get(
                             "engine","agent-image-adapter") for i in items}
        for item in items:
            for key in ("white","old","new"):
                require(wb.sha(read_file(item[key]))==inputs[item["id"]][key],"image changed during comparison")
        report["inputs"] = inputs
        write(args.out,report)


if __name__=="__main__":
    main()
