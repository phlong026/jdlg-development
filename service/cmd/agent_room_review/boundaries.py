"""Extra, independent observations of physical boundaries, never previous verdicts."""
WALL = {
    "A": "同层室内连续分区，边界开放或仅虚线，无窗墙",
    "B": "与同层室内房间共边，有分隔墙、门或内窗",
    "C": "建筑外缘，无相邻室内房间",
    "D": "紧贴楼梯井、挑空或临空栏杆",
    "E": "紧贴同层阳台或露台",
}
EDGE = {
    "A": "向同层室内开放，地面延续",
    "B": "能看见室内分隔或门窗后紧接室内房间",
    "C": "正面存在窗框及窗台或固定窗墙，不根据窗外树木推测近邻",
    "D": "近处半墙或护栏后有落差、挑空，可能有下行扶手",
    "E": "直接可见相接的同层阳台或露台地面",
}
SPAN = {
    "wall": {"A": "窗洞明确，所在墙段两端可定位，未涉及角部家具",
             "B": "有窗，但紧贴柜体、转角、桌位或端点不明，须核对遮挡", "C": "确认无窗"},
    "edge": {"A": "窗框清晰", "B": "不见窗，墙段端点被柜体、帘幕或取景遮住",
             "C": "无窗，整段墙两端结构转角及墙面清晰，家具未挡住两端"},
}


def boundary_packets(packets):
    extra = {}
    for role, source in (("wall", "plan"), ("edge", "render")):
        packet = {"role": role, "rooms": []}
        for plan, room in zip(packets["plan"]["rooms"], packets[source]["rooms"]):
            checks = []
            for index, question in enumerate(room["questions"]):
                prompt = question["question"]
                plan_question = plan["questions"][index]
                options = set(plan_question["options"].values())
                if options == {"室内", "室外"} or "生活阳台" in options:
                    kind = "boundary"
                    prompt += " 只判最近物理边界，阳台统一面向洗衣设备墙。"
                    choices = WALL if role == "wall" else EDGE
                elif options == {"有窗", "无窗"} or (options == {"有", "无"} and
                      "窗" in plan_question["question"] and "台面" not in plan_question["question"]):
                    kind = "span"
                    prompt += " 逐一确认完整墙段的端点，饰面和柜体边缘不等于结构转角。"
                    choices = SPAN[role]
                else:
                    continue
                checks.append(dict(index=index, kind=kind, question=prompt, options=choices))
            if checks:
                packet["rooms"].append(dict(room, questions=checks))
        extra[role] = packet
    return extra


def boundary_labels(packets, records):
    """Decode the two specialist roles without relying on translated option text."""
    codes = {
        ("boundary", "wall"): ("open", "partition", "outside", "drop", "balcony"),
        ("boundary", "edge"): ("open", "partition", "window", "drop", "balcony"),
        ("span", "wall"): ("window", "near_corner", "solid"),
        ("span", "edge"): ("window", "occluded", "solid"),
    }
    results = {}
    for role, packet in packets.items():
        for room, answers in zip(packet["rooms"], records[role]):
            for q, answer in zip(room["questions"], answers):
                kind = q["kind"]
                row = results.setdefault((room["id"], q["index"]), {"kind": kind})
                if row["kind"] != kind:
                    raise ValueError("wrong boundary type")
                options = dict(zip(q["options"].values(), codes[kind, role]))
                row[role] = dict(answer, code=options[answer["value"]] if answer["value"] != "X" else "X")
    for pair in results.values():
        if set(pair) != {"kind", "wall", "edge"}:
            raise ValueError("incomplete physical boundary review")
    return results
