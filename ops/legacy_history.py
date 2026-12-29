"""按历史提交逐项核对旧声明、原版结果、现行声明和两版运行。原名缺失与行为承接分列。"""
import argparse
from collections import defaultdict
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

import p2_history_coverage as coverage
from p2_history_coverage import read, require, write_rows
import replay_legacy_history as replay
import test_history_runtime as runtime

BASE = 'cbc13280603cdf9d8bf08a54f01b6510a64568ff'
DOCS = replay.ROOT/'docs'
ORIGINAL_RULES = '旧用例逐条核对-20261227.tsv'
INDEX = 'P2历史回归索引-20261227.tsv'
SUPPLEMENT = '历史逐项补充映射-20261228.tsv'
CURRENT = '现行逐名结果.tsv'
JOINED = '原标记逐项核验.tsv'
LOCKS = {
    INDEX:'dc8faac1281a6fbc8859dc105b9965eeac9a59431510335360520d13c903df65',
    ORIGINAL_RULES:'056e40a73da5fa4a66294e2409df0b0cfacb1585c4a2cb6b4682b94ec48ee819',
    SUPPLEMENT:'12875477b3db4da4b996626ee610773b6f9e3812a4d466791352b79457ee1163',
}
HEAD = ['旧名行','现行路径','现行完整标题','声明类型','阶段','改前普通或单轮','改前扩展','改后普通或单轮','改后扩展']


def bindings(docs, originals):
    for file, expected in LOCKS.items():
        require(replay.digest((docs/file).read_bytes()) == expected, '映射摘要不符 '+file)
    old = read(docs/ORIGINAL_RULES)
    for _, key, _, path, title, _, _, rule in originals:
        require(old[int(key)-1][:3] == [path,title,rule], '旧声明和判定没有对齐 '+key)
    rows = [[n,*r[3:6],'已有'] for r in read(docs/INDEX)[1:] for n in r[0].split(',') if n]
    require(len(rows)==215 and len({tuple(r[1:3]) for r in rows})==170, '原现行用例清单不完整')
    rows.extend(read(docs/SUPPLEMENT)[1:])
    require({r[0] for r in rows}=={r[1] for r in originals}, '有旧行未关联或来源未知')
    require(len(rows)==len({tuple(r[:3]) for r in rows}), '重复关联')
    return rows


def expected(binding):
    old = 'unseen' if binding[4]=='新增' else 'pass'
    return [old,old,'pass','pass'] if binding[1].endswith('.go') else [old,'—','pass','—']


def observe(binding, stages):
    _,path,title,_,_ = binding
    key = runtime.key(path,title)
    actual = [coverage.single(stage.get(key,[])) if path.endswith('.go') or i%2==0 else '—'
              for i,stage in enumerate(stages)]
    require(actual==expected(binding), f'用例执行缺失、重复、跳过或未通过 {path} {title} {actual}')
    return actual


def check_links(links, rows):
    require(rows==[r+expected(r) for r in links], '现行逐名结果缺失、换名或状态异常')


def check_sources(root, originals, links, base):
    files = {}
    def lines(file):
        if file not in files:
            files[file] = (root/file).read_text().splitlines() if (root/file).is_file() else []
        return files[file]
    for _,_,_,path,title,*_ in originals:
        require(not any(runtime.declaration(s,path)==title for s in lines(path)), '旧名重新出现，须更新处置 '+title)
    for _,path,title,anchor,phase in links:
        hits = sum(runtime.declaration(s,path)==title if anchor=='静态' else anchor in s for s in lines(path))
        require(hits==int(not base or phase=='已有'), '声明位置缺失或重复 '+path+' '+title)


def application_results(logs, stage):
    folder = logs/stage
    status = read(folder/'results.tsv')
    events = defaultdict(list)
    for name in ('mini','admin'):
        require([r[1] for r in status if r[0]==name]==['0'], '应用退出码异常或重复 '+name)
        lines = list(coverage.contents(folder/(name+'.log')))
        require(all(lines.count('# '+k+' 0')==1 for k in ('fail','cancelled','skipped','todo')), 'TAP 汇总异常 '+name)
        for key,state in runtime.tap(lines,name):
            events[key].append(state)
    return events


def stages_for(logs, stage, tags):
    before = application_results(logs,stage)
    stages = [before,defaultdict(list)]
    # 复用固定核验器的 Go 父子用例检查，只在独立临时目录建立只读输入别名。
    with TemporaryDirectory() as temp:
        base = Path(temp)
        for tag,events in zip(tags,stages):
            for suffix in ('.exit','.log'):
                (base/(tag+'-go'+suffix)).symlink_to((logs/(tag+suffix)).resolve(strict=True))
            for key,state in coverage.go_results(runtime,base,tag):
                events[key].append(state)
    return stages


def joined(originals, rows, rules):
    by_id = defaultdict(list)
    for number, result in enumerate(rows,2):
        by_id[result[0]].append(str(number))
    result = [replay.HEADER+['原版回放','改前原名','改后原名','现行逐名结果行','现行检查','原规则说明']]
    for origin in originals:
        positions = by_id[origin[1]]
        require(positions, '旧标记未承接 '+origin[0])
        result.append(origin+['pass','missing','missing',','.join(positions),'pass',rules[int(origin[1])-1][4]])
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--docs',type=Path,default=DOCS)
    modes = parser.add_mutually_exclusive_group(required=True)
    modes.add_argument('--logs',type=Path)
    modes.add_argument('--verify',type=Path)
    parser.add_argument('--base-tree',type=Path)
    parser.add_argument('--output',type=Path)
    args = parser.parse_args()
    out = args.verify or args.output
    originals = replay.origins(args.docs)
    links = bindings(args.docs,originals)
    rules = read(args.docs/ORIGINAL_RULES)
    if args.logs:
        require(out and args.base_tree, '原日志提取需要基线与输出目录')
        sha = subprocess.check_output(['git','rev-parse','HEAD'],cwd=args.base_tree,text=True).strip()
        require(sha==BASE, '改前版本错误')
        check_sources(args.base_tree,originals,links,True)
        check_sources(replay.ROOT,originals,links,False)
        stages = stages_for(args.logs,'Base',['aord','aext']) + stages_for(args.logs,'Final',['cord','cext'])
        measured = [r+observe(r,stages) for r in links]
        replay.verify(originals,read(out/replay.RESULT))
        write_rows(out/CURRENT,[HEAD,*measured])
        write_rows(out/JOINED,joined(originals,measured,rules))
    replay.verify(originals,read(out/replay.RESULT))
    header,*data = read(out/CURRENT)
    require(header==HEAD,'现行表头错误')
    check_links(links,data)
    require(read(out/JOINED)==joined(originals,data,rules),'逐项回查表缺失或来源串用')
    print('118 条原标记分别回放通过，117 个旧名，53 个原提交。')
    print('现行关联',len(data),'条，按路径和完整名称去重',len({tuple(r[1:3])for r in data}),'项。')
    print('所有既有项在两版通过，新增项在工作树通过。每项 Go 均要求普通、扩展两轮。')


if __name__=='__main__':
    main()
