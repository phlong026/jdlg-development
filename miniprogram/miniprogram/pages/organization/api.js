'use strict';

const { request, getOrganizationControlAccess } = require('../../utils/phase3-api');
const base = '/api/v1/miniprogram/organization-control';
module.exports = {
  access: getOrganizationControlAccess,
  exit: (user,action,body) => {
    const path = base + '/exit/' + user;
    return action ? request(path + '/' + action,'POST',body,{},30000,'办理结果尚未确认，请查询原批次')
      : request(path,'GET',{},{},30000);
  },
  overview: () => request(base + '/overview'),
  members: ({keyword,...filters}) => keyword
    ? request(base + '/members/search', 'POST', {keyword}, filters)
    : request(base + '/members', 'GET', {}, filters),
  member: id => request(base + '/members/' + id),
  candidate: id => request(base + '/candidate/' + id),
  events: query => request(base + '/events', 'GET', {}, query),
  preview: input => request(base + '/preview', 'POST', input, {}, 20000),
  commit: input => request(base + '/commit', 'POST', input, {}, 30000, '提交结果尚未确认，请查询原批次'),
  resume: id => request(base + '/operations/' + encodeURIComponent(id) + '/resume', 'POST', {}, {}, 30000),
  status: id => request(base + '/operations/' + encodeURIComponent(id)),
};
