'use strict';
const api = require('../../utils/phase3-api');
const customers = '/api/v1/miniprogram/designer-crm/customers';
const notices = '/api/v1/miniprogram/designer-crm/notices';
const team = '/api/v1/miniprogram/designer-crm/team';
const read = path => (query, grant) => api.request(path, 'GET', {}, query, 15000, undefined, grant);
const one = id => customers + '/' + encodeURIComponent(id);
const save = (path, method, body, grant) => api.request(path, method, body, {}, 15000, '提交结果未确认，请先刷新核对', grant);
function consultationAttachment(customerId, attachmentId, variant) {
  if (!/^ca_[a-f0-9]{32}$/.test(String(attachmentId || ''))) {
    return Promise.reject(Object.assign(new Error('咨询附件编号无效'), {statusCode: 400}));
  }
  const path = one(customerId) + '/consultation/attachments/' + encodeURIComponent(attachmentId) +
    (variant === 'thumbnail' ? '?variant=thumbnail' : '');
  const token = String(wx.getStorageSync('token') || '');
  return new Promise((resolve, reject) => wx.downloadFile({
    url: api.ORIGIN + path, header: api.authHeaders(path, {}), timeout: 60000,
    success(response) {
      const unchanged = token && token === String(wx.getStorageSync('token') || '');
      if (token && !unchanged) {
        reject(Object.assign(new Error('登录账号已变更，图片未打开'), {statusCode:401, code:'CONSULTATION_ACCOUNT_CHANGED'}));
        return;
      }
      if (unchanged && response.statusCode === 200 && response.tempFilePath) {
        resolve(response.tempFilePath);
        return;
      }
      reject(Object.assign(new Error(response.statusCode === 401 ? '登录状态已失效，请重新登录' :
        response.statusCode === 403 ? '客户归属已变化，请刷新后重试' :
        response.statusCode === 404 ? '咨询附件不存在或无权读取' : '咨询图片加载失败，请重试'), {statusCode: response.statusCode}));
    },
    fail() {
      const changed = token && token !== String(wx.getStorageSync('token') || '');
      reject(Object.assign(new Error(changed ? '登录账号已变更，图片未打开' : '咨询图片加载失败，请重试'),
        changed ? {statusCode:401, code:'CONSULTATION_ACCOUNT_CHANGED'} : {networkError:true, code:'CONSULTATION_ATTACHMENT_DOWNLOAD_FAILED'}));
    },
  }));
}
module.exports = {
  access: api.getDesignerCRMAccess,
  teamAccess: api.getTeamCRMAccess,
  overview: read(team + '/overview'),
  customers: read(team + '/customers'),
  members: read(team + '/members'),
  teamDetail: read(team + '/detail'),
  plan: read(team + '/plan'),
  intents: read(team + '/intents'),
  pool: read(customers + '/pool'),
  claim: (id, version) => save(one(id) + '/claim', 'POST', { version }),
  requestReview: (report, reason) => save(customers + '/report-review', 'POST', { report, reason }),
  requests: read(customers + '/requests'),
  newRequest: (id, body) => save(one(id) + '/requests', 'POST', body),
  uploadProof: (id, name, data) => save(one(id) + '/attachments', 'POST', { name, data }),
  approvals: read(team + '/approvals'),
  decision: (id, decision, grant) => save(team + '/approvals/' + encodeURIComponent(id) + '/decision', 'POST', decision, grant),
  proof: (id, file, grant) => read(team + '/approvals/' + encodeURIComponent(id) + '/attachments/' + encodeURIComponent(file))({}, grant),
  notices: () => api.request(notices),
  markSeen: id => save(notices + '/' + encodeURIComponent(id) + '/seen', 'POST', {}),
  list: query => api.request(customers, 'GET', {}, query),
  detail: id => api.request(one(id)),
  consultation: id => api.request(one(id) + '/consultation'),
  consultationAttachment,
  decideConsultation: (id, body) => save(one(id) + '/consultation/action', 'POST', body),
  replyConsultation: (id, body) => save(one(id) + '/consultation/reply', 'POST', body),
  operation: (action, body, grant) => save(team + '/' + action, 'POST', body, grant),
  report: report => save(customers, 'POST', report),
  editReport: (id, version, report) => save(one(id) + '/report', 'POST', { version, report }),
  follow: (id, followup) => save(one(id) + '/followups', 'POST', followup),
};
