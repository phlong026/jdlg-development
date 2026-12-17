'use strict';

function contentModerationMessage(status) {
  if (Number(status) === 422) return '内容含违规信息，请修改后重试';
  if (Number(status) === 503) return '内容审核暂不可用，请稍后重试';
  return '';
}

module.exports = { contentModerationMessage };
