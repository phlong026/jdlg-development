// @ts-nocheck
'use strict';
const api = require('./agent-api');
const { createAgentHomeController, AGENT_HOME_LIMITS } = require('./agent-home');

function native(method, options, failure) {
  return new Promise((resolve, reject) => {
    const fail = error => reject({ message: failure, cancelled: String(error && error.errMsg || '').includes('cancel') });
    try { wx[method]({ ...options, success: resolve, fail }); } catch (error) { fail(error); }
  });
}

function createDetailInput({ conversationId, isCurrent, selectedFiles, onAttachment, onVoice, onState, onError }) {
  let destroyed = false, selection = null, voiceStage = 'idle';
  const current = () => !destroyed && isCurrent();

  // Only use the recorder side of the existing controller. Its separate input
  // buffer keeps a late transcript from replacing text typed during recording.
  const recorder = createAgentHomeController({
    setData(patch) {
      if (!current()) return;
      if (patch.assistantVoiceStage) {
        voiceStage = patch.assistantVoiceStage;
        onState({ voiceStage });
      }
      if (typeof patch.assistantVoiceNeedsSettings === 'boolean') onState({ voiceNeedsSettings: patch.assistantVoiceNeedsSettings });
      if (patch.assistantPrompt) onVoice(patch.assistantPrompt);
      if (patch.assistantError) onError(patch.assistantError);
    },
  });
  recorder.show();

  function voice() {
    if (!current() || selection) return;
    if (voiceStage === 'idle') recorder.input('');
    return recorder.voice();
  }

  function checkLimits(bytes) {
    const files = selectedFiles();
    if (files.length >= AGENT_HOME_LIMITS.attachments) throw new Error('最多添加5份资料，请先移除不需要的附件');
    const size = files.reduce((sum, file) => sum + (Number(file.file_size) || 0), 0);
    if (size + bytes > AGENT_HOME_LIMITS.fileBytes) throw new Error('文件与描述合计最多40MiB，请减少附件大小');
    return AGENT_HOME_LIMITS.attachments - files.length;
  }

  async function choose(kind) {
    if (!current() || selection || voiceStage !== 'idle') return;
    const job = selection = { upload: null };
    const active = () => current() && selection === job;
    onState({ uploading: true });
    try {
      if (!conversationId) throw new Error('暂时无法识别会话，请刷新后再上传');
      const count = checkLimits(0);
      if (!kind) {
        const choice = await native('showActionSheet', { itemColor: '#744125', itemList: ['选择图片', '选择文件（PDF / TXT / MD）'] }, '文件选择未完成，请重试');
        if (!active()) return;
        kind = choice.tapIndex === 0 ? 'image' : 'file';
      }
      const result = kind === 'image'
        ? await native('chooseMedia', { count, mediaType: ['image'], sourceType: ['album', 'camera'] }, '无法选择图片，请检查微信权限或更新微信')
        : await native('chooseMessageFile', { count, type: 'file', extension: ['pdf', 'txt', 'md', 'jpg', 'jpeg', 'png', 'webp'] }, '无法选择文件，请更新微信后重试');
      if (!active()) return;
      const files = result.tempFiles || [];
      if (files.length > count) throw new Error('最多添加5份资料，请重新选择');
      for (const [index, file] of files.entries()) {
        if (!active()) return;
        const filePath = file.tempFilePath || file.path;
        let fileName = file.name;
        if (kind === 'image') {
          const info = await native('getImageInfo', { src: filePath }, '图片读取失败，请重新选择');
          if (!active()) return;
          const type = String(info.type || '').toLowerCase();
          const ext = type === 'jpeg' ? 'jpg' : type;
          if (!['jpg', 'png', 'webp'].includes(ext)) throw new Error('支持 JPG、PNG、WebP 图片，请转换后选择');
          fileName = '参考图-' + Date.now() + '-' + (index + 1) + '.' + ext;
        }
        checkLimits(Number(file.size) || 0);
        // agent-api checks the actual file size, extension and token, and
        // removes its staging copy even if an upload is aborted.
        job.upload = api.uploadAttachment({ filePath, fileName, conversationId });
        const data = await job.upload.promise;
        if (!active()) return;
        job.upload = null;
        const extension = fileName.trim().split('.').pop().toLowerCase();
        const expected = extension === 'pdf' ? 'pdf' : ['txt', 'md'].includes(extension) ? 'text' : 'image';
        if (!data || data.file_kind !== expected || !Number.isSafeInteger(data.file_size) || data.file_size < 1
          || (file.size > 0 && data.file_size !== Number(file.size))) {
          throw new Error('上传结果暂时无法确认，请重试');
        }
        checkLimits(data.file_size);
        onAttachment({ attachment_id: data.attachment_id, file_name: data.file_name, file_kind: data.file_kind, file_size: data.file_size });
      }
    } catch (error) {
      if (active() && !error.cancelled) onError(error.message || '上传失败，请重试');
    } finally {
      if (selection === job) {
        selection = null;
        if (current()) onState({ uploading: false });
      }
    }
  }

  function cancel() {
    recorder.cancelVoice();
    const job = selection;
    selection = null;
    if (job && job.upload) job.upload.abort();
    if (job && current()) onState({ uploading: false });
  }

  return {
    choose, voice, cancel,
    openVoiceSettings() { if (current()) recorder.openVoiceSettings(); },
    destroy() { destroyed = true; cancel(); recorder.destroy(); },
  };
}

module.exports = { createDetailInput };
export {};
