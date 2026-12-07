'use strict';
const fs = require('node:fs');
const vm = require('node:vm');

// 把依赖全局 wx 的页面混入模块（例如 utils/gallery-strip.js）加载进一个带模拟环境的沙箱。
// 页面代码本身跑在 vm 里，混入模块必须和它用同一个 wx、同一套定时器，
// 否则拖动一类的交互拿不到原生接口，或者留下没人清的真实定时器。
module.exports = function loadPageMixin(file, globals = {}) {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(file, 'utf8'), { module, exports: module.exports, ...globals }, { filename: file });
  return module.exports;
};
