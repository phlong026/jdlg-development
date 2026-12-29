'use strict';

// 对齐小程序 setData 的局部字段和数组下标更新。
function setDataPath(target, key, value) {
  const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
  let cursor = target;
  for (let index = 0; index < parts.length - 1; index += 1) {
    const name = parts[index];
    if (cursor[name] === undefined || cursor[name] === null) cursor[name] = {};
    cursor = cursor[name];
  }
  cursor[parts[parts.length - 1]] = value;
}

module.exports = function applyPageData(target, patch) {
  for (const [key, value] of Object.entries(patch)) setDataPath(target, key, value);
};
