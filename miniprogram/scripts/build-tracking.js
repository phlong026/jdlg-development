'use strict';
require('./build-content-templates');
require('./build-agent-parser');
// JS-compatible TypeScript stays readable; typed pages and share helpers use
// the locked compiler runtime already shared with the authentication signer.
// This deterministic build avoids relying on a developer's IDE transpilation settings.
const fs=require('node:fs'),path=require('node:path');
const root=path.join(__dirname,'../miniprogram');
const {compileReader}=require('./compile-content-reader');
const consultationSources=[
 'pages/aicost/reference.ts', 'pages/aicost/aicost.ts', 'pages/aicostresult/aicostresult.ts',
 'utils/buildingEstimate.ts', 'utils/templateBudget.ts',
 'pages/customerservice/customerservice.ts', 'pages/aigenerate/aigenerate.ts',
 'pages/generatedetails/generatedetails.ts', 'utils/consultation-navigation.ts',
];
const commonJSSources = new Set([
 'pages/documentpreview/documentpreview.ts', 'pages/agentdetail/page-book.ts',
 'utils/document-first-page.ts', 'utils/document-preview-prefetch.ts',
]);
const typedSources = new Set([
 ...commonJSSources,
 'pages/template/template.ts', 'pages/templatesquaredetails/templatesquaredetails.ts',
 ...consultationSources,
 'pages/my/my.ts', 'pages/chat/chat.ts',
 'utils/renovation-quota.ts', 'utils/renovation-itemized.ts', 'utils/renovation-v3.ts',
  'pages/index/index.ts', 'pages/contentreader/contentreader.ts',
  'utils/document-customer-share.ts', 'utils/costEstimateShare.ts',
  'utils/renovationCostShareImage.ts', 'pages/aicostshare/aicostshare.ts',
]);
const sources=fs.readdirSync(path.join(root,'utils/tracking')).filter(x=>x.endsWith('.ts')).map(x=>'utils/tracking/'+x).concat([
 ...consultationSources,
 'utils/profile-access.ts',
 'utils/renovation-pricing.ts',
 'utils/renovation-itemized.ts',
 'utils/renovation-quota.ts',
 'utils/renovation-geometry.ts',
 'utils/renovation-report.ts',
 'utils/renovation-v3.ts',
 'utils/costEstimateShare.ts',
 'utils/renovationCostShareImage.ts',
 'pages/aicostshare/aicostshare.ts',
 'utils/protected-media.ts',
 'utils/profile-request-guard.ts',
 'utils/phase3-api.ts',
 'utils/document-first-page.ts',
 'utils/document-preview-prefetch.ts',
 'pages/template/template.ts',
 'pages/templatesquaredetails/templatesquaredetails.ts',
 'utils/document-customer-share.ts',
 'pages/documentpreview/documentpreview.ts',
 'utils/agent-api.ts',
 'utils/agent-references.ts',
 'utils/agent-document.ts',
 'utils/agent-material-version-panel.ts',
 'utils/agent-preview-files.ts',
 'utils/agent-markdown.ts',
 'utils/agent-stream.ts',
 'utils/agent-download.ts',
 'utils/agent-home.ts',
 'utils/agent-task-state.ts',
 'utils/agent-detail-input.ts',
 'utils/wechat-voice.ts',
 'pages/index/index.ts',
 'pages/agentdetail/agentdetail.ts',
 'pages/agentdetail/design-view.ts',
 'pages/agentdetail/plan-review.ts',
 'pages/agentdetail/deliverables.ts',
 'pages/agentdetail/page-book.ts',
 'pages/agentdetail/reply-reader.ts',
 'pages/agenthistory/agenthistory.ts',
 'utils/ai-stream.ts',
 'pages/my/my.ts',
 'pages/chat/chat.ts',
 'utils/ai-video-studio.ts',
 'utils/ai-video-studio-api.ts',
 'utils/ai-video-tutorial.ts',
 'pages/aivideostudio/index.ts',
 'pages/aivideostudio/generate.ts',
 'pages/aivideostudio/materials.ts',
 'pages/aivideostudio/prompts.ts',
 'pages/aivideostudio/tutorial.ts',
 'pages/aivideostudio/polish.ts',
 'pages/aivideostudio/records.ts',
 'pages/aivideostudio/detail.ts',
 'utils/project-collections-api.ts',
 'utils/project-packages-api.ts',
 'pages/projectcollections/projectcollections.ts',
 'pages/teamcollection/teamcollection.ts',
 'pages/collectionreader/collectionreader.ts',
 'pages/projectpackage/projectpackage.ts',
 'pages/projectpackageview/projectpackageview.ts',
 'pages/projectinvite/projectinvite.ts',
 'pages/contentreader/contentreader.ts',
 'pages/messagecenter/messagecenter.ts',
 'pages/contentworkbench/contentworkbench.ts',
 'pages/contentedit/contentedit.ts',
 'pages/contentwriting/contentwriting.ts',
 'pages/nativereferences/nativereferences.ts',
 'pages/sharevisits/sharevisits.ts',
 'pages/visitdetail/visitdetail.ts',
 'components/renovation-report/index.ts',
 'components/renovation-measurement-editor/index.ts',
 'pages/renovationbudget/index.ts',
 'pages/renovationbudget/result.ts'
]);
let failed=false;
for (const source of sources) {
  const file = path.join(root, source);
  const js = file.replace(/\.ts$/, '.js');
  const sourceText = fs.readFileSync(file, 'utf8');
  // Native document preview is loaded as a page script without module exports.
  const pageScript = sourceText.replace(/\nexport \{\};\n?$/, '\n');
  const output = typedSources.has(source)
    ? compileReader(commonJSSources.has(source) ? pageScript : sourceText, file)
    : pageScript.replace(/^\/\/ @ts-nocheck\n/, '');
  if (!process.argv.includes('--check')) {
    fs.writeFileSync(js, output);
  } else if (fs.readFileSync(js, 'utf8') !== output) {
    console.error('Source/build mismatch: ' + source);
    failed = true;
  }
}
// Native WXSS loads these shared styles in place. Keep imports external
// (including those after page rules) and check the shared outputs too.
const sharedStyles = ['styles/agent-send', 'styles/agent-controls', 'pages/agentdetail/review-sheets'];
const styles = [
  ...sharedStyles,
  'pages/agentdetail/agentdetail', 'pages/agentdetail/plan-review',
  'pages/agentdetail/deliverables', 'pages/agentdetail/page-book',
  'pages/agenthistory/agenthistory', 'pages/index/index',
];
function buildStyle(name, source) {
  const lines = fs.readFileSync(source, 'utf8').split('\n');
  const compiled = lines.map(line => {
    if (!line.startsWith('@import "') || !line.endsWith('";')) return line;
    const spec = line.slice('@import "'.length, -2);
    const target = path.posix.join(path.posix.dirname(name), spec);
    if (!sharedStyles.includes(target)) throw new Error('Unregistered Agent style import: ' + line);
    return '@import "' + spec + '.wxss";';
  });
  if (name !== 'pages/index/index') return compiled.join('\n');

  // The homepage alone uses nested Sass. Keep its leading WXSS imports
  // out of the Sass compiler so their content is not inlined or reordered.
  const header = [];
  while (compiled[0]?.startsWith('@import "')) header.push(compiled.shift());
  const css = require('../tests/report-runtime')('sass').compileString(compiled.join('\n'), {
    url: require('node:url').pathToFileURL(source), style: 'expanded', charset: false,
  }).css.trimEnd();
  return [...header, css, ''].join('\n');
}
for (const name of styles) {
  const source = path.join(root, name + '.scss');
  const output = path.join(root, name + '.wxss');
  const content = buildStyle(name, source);
  if (process.argv.includes('--check')) {
    if (!fs.existsSync(output) || fs.readFileSync(output, 'utf8') !== content) {
      console.error('Source/build mismatch: ' + path.relative(root, source));
      failed = true;
    }
  } else fs.writeFileSync(output, content);
}
if(failed)process.exitCode=1;
