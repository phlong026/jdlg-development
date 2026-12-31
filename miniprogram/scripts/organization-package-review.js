'use strict';
// Local preflight only. Never invokes preview/upload and never signs a release.
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '../miniprogram');
const expected = {
  'pages/organization': ['manage'],
  'pages/designercrm': ['customers/customers','detail/detail','report/report','team/team','workflow/workflow'],
  'pages/customerservice': ['customerservice','requests/requests'],
  'pages/aigenerate': ['aigenerate'],
};
const minimumBytes = 224 * 1024;

function review(candidate, report) {
  const pending = {status:'pending', signed:false};
  if (!report || report.source !== 'wechat-official' || !/^[a-f0-9]{40}$/.test(candidate)
      || report.candidate !== candidate || report.subpackagesChecked !== true
      || !Number.isSafeInteger(report.limitBytes) || report.limitBytes <= 0
      || !Number.isSafeInteger(report.usedBytes) || report.usedBytes <= 0) return pending;
  const remainingBytes = report.limitBytes - report.usedBytes;
  return {signed:false, status:remainingBytes < minimumBytes ? 'retest' : 'verify-original',
    remainingBytes, shortfallBytes:Math.max(0, minimumBytes - remainingBytes)};
}

function inspectPackages(config) {
  const errors=[], pages=[], shared=new Set();
  const packages=config.subPackages || config.subpackages || [];
  for (const [dir, names] of Object.entries(expected)) {
    const match=packages.filter(p=>p.root===dir);
    for (const name of names) {
      const page=dir+'/'+name;
      if (match.length!==1 || !match[0].pages.includes(name) || config.pages.includes(page)) errors.push(page);
      for (const ext of ['.js','.wxml','.json']) {
        if (!fs.existsSync(path.join(root,page+ext))) errors.push(page+ext);
      }
      pages.push(page);
    }
  }
  const art=['arrow','browse','build','fuzzy','human','records','villa'].map(x=>'pages/customerservice/art/'+x+'.svg');
  for (const file of art) if (!fs.existsSync(path.join(root,file))) errors.push(file);
  const within=(file, dir)=>file.startsWith(dir+'/');
  // Static literal imports only. Route URLs used for navigation are not package imports.
  const checkFiles=(files,dir)=>{
    for (const file of files) {
      const code=fs.readFileSync(path.join(root,file),'utf8');
      for (const [,spec] of code.matchAll(/\brequire\(\s*['"](\.[^'"]+)['"]\s*\)/g)) {
        const target=path.posix.join(path.posix.dirname(file),spec);
        const other=packages.find(p=>within(target,p.root));
        if (other && other.root!==dir) errors.push(file+' → '+target);
        if (dir && !other) shared.add(target.endsWith('.js')?target:target+'.js');
      }
    }
  };
  for (const dir of Object.keys(expected)) {
    const files=fs.readdirSync(path.join(root,dir),{recursive:true});
    checkFiles(files.filter(f=>f.endsWith('.js')).map(f=>dir+'/'+f),dir);
  }
  checkFiles(['app.js',...config.pages.map(p=>p+'.js')].filter(f=>fs.existsSync(path.join(root,f))),null);
  return {pages, art, shared:[...shared].sort(),errors};
}

module.exports={review,inspectPackages};
if (require.main===module) {
  const [, , candidate, file]=process.argv;
  const packages=inspectPackages(require('../miniprogram/app.json'));
  const result=review(candidate,file && JSON.parse(fs.readFileSync(file,'utf8')));
  console.log(JSON.stringify({candidate,minimumBytes,packages,result},null,2));
  if (packages.errors.length || result.status==='retest') process.exitCode=1;
}
