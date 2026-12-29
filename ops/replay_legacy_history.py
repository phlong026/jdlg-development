"""离线回放 118 条原始声明。只用固定的本地 Git 对象、依赖缓存及一次性 MySQL 8。"""
import argparse
from collections import Counter, defaultdict
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import secrets
import subprocess
from tempfile import TemporaryDirectory
import time

import audit_bug_history as audit
from p2_history_coverage import read, require, write_rows
import test_history_runtime as runtime

ROOT = Path(__file__).resolve().parents[1]
ORIGINAL = '历史逐项旧例-20261228.tsv'
SOURCE_DIGEST = '2f21dcb1096ce596815994a6f9bf9f78867994ec2868648b4adf9343b5e0d8ab'
# 包含所有历史文件的非目标用例和 9 个 Go 子例。只保存名称摘要，不保存 stdout。
RESULT_DIGEST = 'd464151b44298f5554a427db5e324e6e097efdec934575656cfcd1d8ab9199ec'
RESULT = '原始回放.tsv'
HEADER = ['原标记行','旧名行','原始提交','原始路径','原始标题','原始行','文件SHA256','原判定']
COLUMNS = HEADER + ['执行批次','批次通过数','批次标题SHA256','原始结果']


def digest(content):
    return hashlib.sha256(content).hexdigest()


def fingerprint(values):
    return digest(json.dumps(sorted(values), ensure_ascii=False).encode())


def origins(docs=ROOT/'docs'):
    path = docs / ORIGINAL
    require(digest(path.read_bytes()) == SOURCE_DIGEST, '原标记、提交或声明绑定已变')
    head, *rows = read(path)
    require(head == HEADER and len(rows) == len({r[0] for r in rows}) == 118, '原始标记数不符')
    require(len({r[2] for r in rows}) == 53 and len({tuple(r[3:5]) for r in rows}) == 117,
            '原始提交或重复记录缺失')
    return rows


def check_source(row, content):
    _, _, _, path, title, line, checksum, _ = row
    require(digest(content) == checksum, '原文件摘要不符 ' + path)
    hits = [str(i) for i,s in enumerate(content.decode().splitlines(),1) if runtime.declaration(s,path)==title]
    require(hits == [line], '旧声明不唯一或位置不符 ' + title)


def node_passes(lines):
    entries = list(runtime.tap(lines, 'legacy'))
    names = [name for (_,name),state in entries if state == 'pass']
    require(names and len(entries) == len(set(names)), '原 TAP 有重复、跳过或失败')
    for key in ('tests','pass','fail','cancelled','skipped','todo'):
        want = len(names) if key in ('tests','pass') else 0
        require([s for s in lines if s.startswith('# '+key+' ')] == [f'# {key} {want}'], '原 TAP 汇总异常 '+key)
    return names


def go_passes(lines, package, selected):
    events = [json.loads(s) for s in lines if s.startswith('{')]
    for event in events:
        require(event.get('Package') == package and event['Action'] not in ('fail','skip','build-fail'),
                '原 Go 包异常、失败或跳过 ' + package)
    names = [e['Test'] for e in events if e.get('Test') and e['Action']=='pass']
    require(len(set(names)) == len(names) and Counter(n for n in names if '/' not in n)==Counter(selected),
            '原 Go 用例缺失或重名')
    require([e['Action'] for e in events if not e.get('Test') and e['Action'] in ('start','pass')]==['start','pass'],
            '原 Go 包没有完成')
    return names


def batch(row):
    path = Path(row[3])
    return row[2][:12]+'-'+(path.parent.name if path.suffix=='.go' else path.name)


def verify(originals, evidence):
    require(evidence[0]==COLUMNS and [r[:8] for r in evidence[1:]]==originals, '原始回放行被删除、调换或串用')
    groups = set()
    for row in evidence[1:]:
        key,count,checksum,status = row[8:]
        require(key == batch(row) and status=='pass', '原始回放不通过 '+row[0])
        groups.add((key,int(count),checksum))
    require(len(groups)==70 and fingerprint(groups)==RESULT_DIGEST, '历史批次、非目标用例或子例发生漂移')


def execute(command, **options):
    result = subprocess.run(command, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, **options)
    require(not result.returncode, f'{command[0]} 执行失败，退出码 {result.returncode}')
    return result.stdout


@contextmanager
def isolated_database(needed):
    if not needed:
        yield {}
        return
    secret = secrets.token_hex(24)
    container = execute(['docker','run','--pull=never','--rm','-d','-p','127.0.0.1::3306',
                         '-e','MYSQL_ROOT_PASSWORD','mysql:8'],timeout=60,
                        env={**os.environ,'MYSQL_ROOT_PASSWORD':secret}).decode().strip()
    try:
        addr = execute(['docker','port',container,'3306/tcp'], timeout=15).decode().strip()
        require(addr.startswith('127.0.0.1:') and addr.partition(':')[2].isdigit(), '拒绝非本机数据库')
        probe = 'export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"; mysql --no-defaults --protocol=TCP --host=127.0.0.1 -u root -e "SELECT 1"'
        for _ in range(120):
            if subprocess.run(['docker','exec',container,'sh','-ec',probe],capture_output=True,timeout=10).returncode==0:
                break
            time.sleep(1)
        else:
            raise RuntimeError('一次性数据库未就绪')
        yield {'PHONE_IDENTITY_MYSQL_TEST_DSN':f'root:{secret}@tcp({addr})/p1_phone?charset=utf8mb4&parseTime=true&loc=Local'}
    finally:
        execute(['docker','stop','-t','8',container],timeout=30)


def dependencies(temp, source, env):
    lock = source/'package-lock.json'
    folder = temp/digest(lock.read_bytes())
    if not folder.exists():
        folder.mkdir()
        for name in ('package.json','package-lock.json'):
            (folder/name).write_bytes((source/name).read_bytes())
        execute(['npm','ci','--offline','--ignore-scripts','--no-audit','--no-fund',
                 '--registry=https://registry.npmjs.org/','--replace-registry-host=always'],
                cwd=folder,env={**env,'NPM_CONFIG_USERCONFIG':os.devnull},timeout=120)
    (source/'node_modules').symlink_to(folder/'node_modules',target_is_directory=True)


def run_batch(folder, group, env):
    path = Path(group[0][3])
    titles = [r[4] for r in group]
    if path.suffix == '.go':
        require(all(title.isascii() and title.isidentifier() for title in titles), 'Go 名称异常')
        command = ['go','test','-mod=readonly','-count=1','-timeout=14m','-json','-run',
                   '^('+'|'.join(titles)+')$','./'+str(path.parent.relative_to('service'))]
        with isolated_database(path.parent == Path('service/model')) as extra:
            lines = execute(command,cwd=folder,env={**env,**extra},timeout=900).decode().splitlines()
        names = go_passes(lines, str(path.parent), titles)
    else:
        lines = execute(['node','--test','--test-reporter=tap',str(path.relative_to(folder.name))],
                        cwd=folder,env=env,timeout=120).decode().splitlines()
        names = node_passes(lines)
    require(all(names.count(title)==1 for title in titles), '回放未运行指定标题 '+batch(group[0]))
    return len(names),fingerprint(names)


def replay(rows, temp):
    env = {k:os.environ[k] for k in ('PATH','HOME','TMPDIR','LANG','LC_ALL','GOCACHE') if k in os.environ}
    env.update(GOPROXY='off',GOTOOLCHAIN='local',GOWORK='off',GOENV='off',GOMAXPROCS='2',
               GOARCH=os.getenv('GOARCH','amd64'),CGO_ENABLED='1')
    env['WXML_COMPILER'] = os.getenv('WXML_COMPILER') or '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc'
    require(os.access(env['WXML_COMPILER'],os.X_OK),'缺少原生 WXML 编译器')
    require(execute(['node','--version'],env=env,timeout=10).startswith(b'v20.'),'历史环境使用 Node 20')
    snapshots = defaultdict(list)
    for row in rows:
        snapshots[row[2],Path(row[3]).parts[0]].append(row)
    outcomes = {}
    # 先装历史后台。部分小程序快照按原 report-runtime.js 读取同版 TypeScript。
    for (commit,app), records in sorted(snapshots.items(),key=lambda item:item[0][1]):
        with TemporaryDirectory(dir=temp) as scratch:
            folder = Path(scratch)/app
            archive = execute(['git','--no-replace-objects','archive',commit,'--',app],cwd=ROOT,timeout=90,
                              env={**env,'GIT_NO_LAZY_FETCH':'1'})
            execute(['tar','-xf','-','-C',scratch],input=archive,timeout=90)
            if app!='service':
                dependencies(temp,folder,env)
                ts = json.loads(audit.git('show',commit+':background/package-lock.json'))['packages']['node_modules/typescript']
                if app=='background':
                    compiler = ts['integrity']
                    env['REPORT_TEST_NODE_MODULES'] = str((folder/'node_modules').resolve())
                require(ts['version']=='5.9.3' and ts['integrity']==compiler, '历史 TypeScript 版本不符')
            groups = defaultdict(list)
            for row in records:
                check_source(row,(Path(scratch)/row[3]).read_bytes())
                groups[batch(row)].append(row)
            for key, group in groups.items():
                print('回放',key,flush=True)
                outcomes[key] = run_batch(folder,group,env)
    return [COLUMNS, *[r+[batch(r),str(outcomes[batch(r)][0]),outcomes[batch(r)][1],'pass'] for r in rows]]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True,type=Path)
    args = parser.parse_args()
    rows = origins()
    with TemporaryDirectory(prefix='history-replay-') as work:
        result = replay(rows,Path(work))
    verify(rows,result)
    args.output.mkdir(parents=True,exist_ok=True)
    write_rows(args.output/RESULT,result)
    print('118 条原始声明全部通过。60 次 Node 文件运行，10 次 Go 包运行。')


if __name__=='__main__':
    main()
