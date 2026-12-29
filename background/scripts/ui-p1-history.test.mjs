// Historical P1 regression contracts for the administration UI.
// These tests execute configuration data, parse the production TSX and compile the
// production SCSS. CSS assertions prove emitted declarations only; they are not a
// substitute for browser, device, safe-area or visual acceptance testing.
//
// A single historical rule can be demonstrated red before green without copying an
// old source tree, for example:
//   JDLG_UI_P1_REF=8c3fde8f^ node --test --test-name-pattern=8c3fde8f scripts/ui-p1-history.test.mjs
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import vm from 'node:vm';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import postcss from 'postcss';
import * as sass from 'sass';

const require = createRequire(import.meta.url);
const ts = require('typescript');
const backgroundRoot = fileURLToPath(new URL('..', import.meta.url));
const repositoryRoot = path.dirname(backgroundRoot);
const historyRef = process.env.JDLG_UI_P1_REF?.trim();

function read(relativePath) {
  if (!historyRef) return fs.readFileSync(path.join(backgroundRoot, relativePath), 'utf8');
  const result = spawnSync('git', ['show', `${historyRef}:background/${relativePath}`], {
    cwd: repositoryRoot,
    encoding: 'utf8',
    maxBuffer: 8 * 1024 * 1024,
  });
  assert.equal(result.status, 0, result.stderr || `Cannot read ${relativePath} at ${historyRef}`);
  return result.stdout;
}

const compiled = new Map();
function stylesheet(relativePath) {
  const key = `${historyRef || 'worktree'}:${relativePath}`;
  if (!compiled.has(key)) {
    const css = sass.compileString(read(relativePath), {
      logger: sass.Logger.silent,
      url: new URL(`file://${path.join(backgroundRoot, relativePath)}`),
    }).css;
    compiled.set(key, postcss.parse(css));
  }
  return compiled.get(key);
}

function containingMedia(rule) {
  for (let parent = rule.parent; parent; parent = parent.parent) {
    if (parent.type === 'atrule' && parent.name === 'media') return parent.params;
  }
  return '';
}

function matchingRules(relativePath, selectorSuffix, mediaPattern = null) {
  const found = [];
  stylesheet(relativePath).walkRules(rule => {
    const matches = rule.selectors?.some(selector => selector.trim().endsWith(selectorSuffix));
    if (!matches) return;
    const media = containingMedia(rule);
    if (mediaPattern ? mediaPattern.test(media) : media === '') found.push(rule);
  });
  return found;
}

function declarations(relativePath, selectorSuffix, mediaPattern = null) {
  const values = {};
  for (const rule of matchingRules(relativePath, selectorSuffix, mediaPattern)) {
    rule.nodes?.forEach(node => {
      if (node.type === 'decl') values[node.prop] = node.value;
    });
  }
  return values;
}

function declarationNodes(relativePath, selectorSuffix, mediaPattern = null) {
  return matchingRules(relativePath, selectorSuffix, mediaPattern)
    .flatMap(rule => rule.nodes?.filter(node => node.type === 'decl') || []);
}

function parseTSX(relativePath) {
  return ts.createSourceFile(relativePath, read(relativePath), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
}

function descendants(root, predicate) {
  const found = [];
  const visit = node => {
    if (predicate(node)) found.push(node);
    ts.forEachChild(node, visit);
  };
  visit(root);
  return found;
}

const phone = /max-width:\s*768px/;

test('8c3fde8f: user workbench keeps phone search and navigation compact', () => {
  const source = read('src/pages/userWorkbench.tsx');
  for (const className of ['workbench-breadcrumb-row', 'search-row', 'workbench-search-box', 'workbench-search-input']) {
    assert.match(source, new RegExp(`className=["']${className}["']`), className);
  }

  const breadcrumb = declarations('src/pages/userWorkbench.scss', '.workbench-breadcrumb-row', phone);
  assert.equal(breadcrumb['flex-wrap'], 'nowrap');
  assert.equal(breadcrumb['overflow-x'], 'auto');
  const jump = declarations('src/pages/userWorkbench.scss', '.workbench-breadcrumb-row .link-button', phone);
  assert.equal(jump.flex, 'none');
  assert.equal(jump['white-space'], 'nowrap');
  assert.equal(jump['min-height'], '34px');

  const search = declarationNodes('src/pages/userWorkbench.scss', '.search-row', phone);
  assert.equal(search.some(node => node.prop === 'flex-direction' && node.value === 'column'), false,
    'phone search must not stack and squeeze the flex input');
  assert.equal(declarations('src/pages/userWorkbench.scss', '.search-row .workbench-search-box', phone).height, '46px');
  assert.equal(declarations('src/pages/userWorkbench.scss', '.search-row .btn-primary', phone).flex, 'none');
  const record = declarations('src/pages/userWorkbench.scss', '.user-workbench-page .content-main .mini-record-item', phone);
  assert.equal(record['flex-direction'], 'row');
  assert.equal(record['align-items'], 'flex-start');
});

test('79ee0c8d: single-select arrows compile consistently and retain forced-colour fallback', () => {
  const selector = 'select:not([multiple]):not([size])';
  const normal = declarations('src/index.scss', selector);
  assert.equal(normal.appearance, 'none');
  assert.match(normal['background-image'], /^url\("data:image\/svg\+xml/);
  assert.equal(normal['background-repeat'], 'no-repeat');
  assert.equal(normal['background-position'], 'right 10px center');
  assert.equal(normal['background-size'], '14px 14px');
  assert.equal(normal['padding-right'], '30px');
  for (const property of ['background-image', 'background-repeat', 'background-position', 'background-size', 'padding-right']) {
    const node = declarationNodes('src/index.scss', selector).find(item => item.prop === property);
    assert.equal(node?.important, true, `${property} must survive page background/padding shorthands`);
  }

  const highContrast = declarations('src/index.scss', selector, /forced-colors:\s*active/);
  assert.equal(highContrast.appearance, 'auto');
  assert.equal(highContrast['background-image'], 'none');
});

test('59324445: mobile orders collapse secondary controls, use cards and expose load failures', () => {
  const orders = read('src/pages/orderCenter.tsx');
  assert.match(orders, /const \[showMobileFilters,\s*setShowMobileFilters\]\s*=\s*useState\(false\)/);
  assert.match(orders, /aria-expanded=\{showMobileFilters\}/);
  assert.match(orders, /setShowMobileFilters\(\(value\)\s*=>\s*!value\)/);
  assert.match(orders, /open=\{kpiUserChoice\s*\?\?\s*!isMobile\}/,
    'fund overview defaults open on desktop and closed on mobile');
  assert.match(orders, /\{isMobile\s*\?\s*\([\s\S]*className="order-card-list"[\s\S]*:\s*\([\s\S]*className="order-center-table-container"/);
  assert.match(orders, /detailLogsError\s*\?\s*\([\s\S]*role="alert"[\s\S]*loadDetailLogs/);

  const toggle = declarations('src/pages/orderCenter.scss', '.mobile-filter-toggle', phone);
  assert.equal(toggle.display, 'inline-flex');
  assert.equal(declarations('src/pages/orderCenter.scss', '.mobile-collapsible', phone).display, 'none');
  const open = declarations('src/pages/orderCenter.scss', '.mobile-collapsible.is-open', phone);
  assert.equal(open.display, 'flex');
  assert.equal(open['flex-direction'], 'column');
  assert.equal(declarations('src/pages/orderCenter.scss', '.fund-kpi-summary', phone).display, 'flex');
  const tabs = declarations('src/pages/orderCenter.scss', '.status-tabs', phone);
  assert.equal(tabs['flex-wrap'], 'nowrap');
  assert.equal(tabs['overflow-x'], 'auto');

  const virtualPay = read('src/pages/virtualPay.tsx');
  assert.match(virtualPay, /className="vp-load-error" role="alert"/);
  assert.match(virtualPay, /onClick=\{\(\)\s*=>\s*void loadData\(page\)\}/);
  const error = declarations('src/pages/virtualPay.scss', '.vp-load-error');
  assert.equal(error.display, 'flex');
  assert.equal(error.color, '#b42323');
});

test('1db342a1: navigation executes in the agreed business-priority order', () => {
  const source = read('src/component/navConfig.ts');
  const javascript = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
      esModuleInterop: true,
    },
  }).outputText;
  const moduleRef = { exports: {} };
  vm.runInNewContext(javascript, {
    module: moduleRef,
    exports: moduleRef.exports,
    require(name) {
      if (name === 'react-icons/fi') return new Proxy({}, { get: (_, icon) => icon });
      throw new Error(`Unexpected nav dependency: ${name}`);
    },
  });
  const groups = moduleRef.exports.navGroups;
  const atPath = pathName => {
    const index = groups.findIndex(group => group.pages.some(page => page.path === pathName));
    assert.notEqual(index, -1, `${pathName} navigation group exists`);
    return index;
  };
  const pinnedSettings = groups.findIndex(group => group.pinned === true);
  assert.notEqual(pinnedSettings, -1, 'pinned settings group exists');
  assert.ok(atPath('/share-tracking') < atPath('/customer-leads'), 'share visits precede sales leads');
  assert.ok(atPath('/customer-leads') < atPath('/risk-control'), 'sales stays in the high-frequency half');
  assert.ok(atPath('/risk-control') < atPath('/support-tickets'), 'exception tickets follow normal business groups');
  assert.equal(atPath('/support-tickets'), pinnedSettings - 1, 'exception tickets are last except pinned settings');
});

test('7de07298: designer auto-selection keeps the mobile list closed until a real row click', () => {
  const tree = parseTSX('src/pages/designerCenter.tsx');
  const declarationsFound = descendants(tree, node => ts.isVariableDeclaration(node) && node.name.getText() === 'selectDesigner');
  assert.equal(declarationsFound.length, 1);
  const selectBody = declarationsFound[0].initializer?.getText() || '';
  assert.doesNotMatch(selectBody, /setMobileDetailOpen/,
    'async default selection must not be treated as a mobile row click');

  const clickHandlers = descendants(tree, node => ts.isJsxAttribute(node) && node.name.getText() === 'onClick')
    .map(node => node.initializer?.getText() || '')
    .filter(text => /setMobileDetailOpen\(true\)/.test(text));
  assert.equal(clickHandlers.length, 1, 'only the designer row click opens mobile detail');
  assert.match(clickHandlers[0], /selectDesigner\(item\.user_id\)[\s\S]*setMobileDetailOpen\(true\)/);
  assert.match(read('src/pages/designerCenter.tsx'), /designer-detail-back[\s\S]*setMobileDetailOpen\(false\)/);
});

test('6051605b: five account pages retain their phone information architecture', () => {
  for (const contract of [
    ['src/pages/users.tsx', 'src/pages/users.scss', '.users-table-wrap', '.users-cards', 'user-card'],
    ['src/pages/certification.tsx', 'src/pages/certification.scss', '.admin-table-region', '.cert-cards', 'cert-card'],
    ['src/pages/membershipOperations.tsx', 'src/pages/membershipOperations.scss', '.membership-table-wrap', '.membership-cards', 'membership-card'],
  ]) {
    const [tsx, scss, tableSelector, cardsSelector, cardClass] = contract;
    assert.match(read(tsx), new RegExp(`\\b${cardClass}\\b`), `${tsx} renders phone cards`);
    assert.equal(declarations(scss, cardsSelector).display, 'none', `${cardsSelector} stays hidden on desktop`);
    assert.equal(declarations(scss, tableSelector, phone).display, 'none', `${tableSelector} hides on phones`);
    assert.equal(declarations(scss, cardsSelector, phone).display, 'flex', `${cardsSelector} replaces the table on phones`);
  }

  const tablet = /max-width:\s*1024px/;
  assert.equal(declarations('src/pages/designerCenter.scss', '.designer-center-grid .designer-detail-panel', tablet).display, 'none');
  assert.equal(declarations('src/pages/designerCenter.scss', '.designer-center-grid.mobile-detail-open .designer-list-panel', tablet).display, 'none');
  assert.equal(declarations('src/pages/designerCenter.scss', '.designer-center-grid.mobile-detail-open .designer-detail-panel', tablet).display, 'flex');
  assert.equal(declarations('src/pages/designerCenter.scss', '.designer-center-grid.mobile-detail-open .designer-detail-back', tablet).display, 'inline-flex');

  const trackingFields = declarations('src/pages/shareTracking.scss', '.st-filter-fields', phone);
  assert.equal(trackingFields.display, 'grid');
  assert.equal(trackingFields['grid-template-columns'], 'repeat(2, minmax(0, 1fr))');
  const narrow = /max-width:\s*600px/;
  assert.equal(declarations('src/pages/shareTracking.scss', '.st-cards', narrow)['grid-template-columns'], 'minmax(0, 1fr)');
  assert.equal(declarations('src/pages/shareTracking.scss', '.st-content-actions', narrow).display, 'grid');

});
