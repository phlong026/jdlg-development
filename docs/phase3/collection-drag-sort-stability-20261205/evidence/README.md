# 合集拖拽排序稳定性验证

## 模拟环境证据

- `dragging-before-after.png`：修复前与修复后的拖动中状态对比。
- `old-dragging.png` / `new-dragging.png`：两侧原始状态截图。
- `drag-state-fixture.html`：按 `miniprogram/pages/projectcollections/projectcollections.wxml` 和同名 WXSS 的修复前/修复后规则生成的 375×812 模拟状态。它用于隔离视觉对比，不写入真实合集数据。
- 修复前会注入全行拖拽图标、隐藏公共行文案并改变行高/提示占位；修复后仅隐藏原行占位并移动跟随层，提示改用覆盖层。

## 自动化验证

```bash
node --test tests/collection-touch-drag.test.js tests/project-collections-pages.test.js
# 73 tests, 73 pass, 0 fail

REPORT_TEST_NODE_MODULES=/Users/honor.pei/orca/workspaces/JDLG/p1-membership-1203/background/node_modules npm run typecheck
# TypeScript: 0 errors

REPORT_TEST_NODE_MODULES=/Users/honor.pei/orca/workspaces/JDLG/p1-membership-1203/background/node_modules WXML_COMPILER=/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc node --test tests/*.test.js
# 2637 tests, 2637 pass, 0 skipped, 0 fail
```

测试覆盖拖动中数据顺序不变、取消拖动不请求、慢网松手直到刷新后统一落位、排序失败恢复原位、松手排序后提示“合集顺序已调整”，以及拖入合集或拖回根级松手后提交对应 `parent_id` 并展示既有提示。
