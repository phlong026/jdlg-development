'use strict';
const { id, day, permissionOptions, actions } = require('./presentation');

function initialForm(member, group, groupOptions) {
  const groupIndex = Math.max(0, groupOptions.findIndex(g => g.id === member?.group?.id));
  return {
    name:group?.name || '', displayName:member?.nickname || '', jobTitle:member?.title || '', reason:'',
    groupIndex, account:'', seat:!!member?.seat_enabled, crm:!!member?.personal_crm.requested,
    role:member?.role || 'member', expires:member?.expires || '',
    assign:!!member?.permissions.includes('assign'), remind:!!member?.permissions.includes('remind'),
    transfer:!!member?.permissions.includes('transfer'), approve:!!member?.permissions.includes('approve'),
  };
}
function validateRole(data) {
  const { form, member, groupOptions, maxDay } = data;
  if (!member?.active || member.role === 'boss' || !['member','supervisor'].includes(form.role)) {
    throw Error('机构负责人仅可由平台指定或更换');
  }
  // A legacy supervisor may have no personal business group. Never use a
  // designer's membership to change an existing management appointment.
  const incumbent = member.role === 'supervisor';
  const group = incumbent ? groupOptions.find(g => g.id === member.managementGroupId) : groupOptions[form.groupIndex];
  if (incumbent && (!group?.id || group.supervisor_user_id !== member.user_id)) throw Error('原主管任命已变化，请重新核对管理组');
  if (!incumbent && (!group?.id || !member.group?.id || group.id !== member.group.id)) throw Error('请先将成员调整至本机构的有效业务组');
  const fields = {user_id:member.user_id, group_id:group.id, group_version:group.version, role:form.role, permissions:[], action:'role'};
  if (form.role === 'member') {
    if (member.role !== 'supervisor') throw Error('角色未改变，无需保存');
    return fields;
  }
  // Editing actions alone must not extend a mid-day appointment to midnight.
  const retainEnd = member.role === 'supervisor' && member.expiresAt && form.expires === member.expires;
  const expires = retainEnd ? Date.parse(member.expiresAt) : Date.parse(form.expires + 'T23:59:59.999+08:00');
  if (!Number.isFinite(expires) || day(expires,!!retainEnd) !== form.expires || expires <= Date.now()) throw Error('请选择未过期的主管截止日期');
  if (!maxDay || expires > Date.parse(data.overview.organization.expires_at)) throw Error('主管截止日期不能超过机构授权期限');
  const policy = data.overview.policy;
  if (!policy?.owner_permissions?.includes('view') || !policy?.supervisor_permissions?.includes('view')) throw Error('机构尚未开放本组查看权限');
  fields.permissions = ['view', ...permissionOptions(policy,form).filter(o => o.enabled).map(o => o.key)];
  fields.expires_at_ms = expires;
  if (group.supervisor_user_id && group.supervisor_user_id !== member.user_id) {
    fields.action = 'replace';
    fields.previous_user_id = group.supervisor_user_id;
  }
  return fields;
}

function changeFields(data, remove) {
  const {view,form,group,groups,candidate,member,step,overview,groupOptions} = data;
  const target = groupOptions[form.groupIndex];
  if (remove && view === 'group' && group) return {action:'group_remove',group_id:group.id,group_version:group.version};
  if (view === 'create' || view === 'rename') {
    const name = form.name.trim();
    if (!name || Array.from(name).length > 64) throw Error('请输入 1 至 64 个字符的小组名称');
    if (groups.some(g => g.name.trim().toLowerCase() === name.toLowerCase())) throw Error('已有同名小组，请换一个名称');
    return view === 'create' ? {action:'group_create',name} : {action:'group_rename',name,group_id:group.id,group_version:group.version};
  }
  if (view === 'edit' && member?.active) {
    const display_name = form.displayName.trim(), job_title = form.jobTitle.trim();
    if (!display_name) throw Error('请填写成员在本机构的姓名');
    if (display_name === member.nickname && job_title === member.title) throw Error('资料未改变，无需保存');
    return {action:'profile',user_id:member.user_id,display_name,job_title};
  }
  if (view === 'add') {
    if (step !== 2 || !target || (!member && (candidate?.status !== 'available' || candidate.user_id !== id(form.account)))) {
      throw Error('请先核对账号并设置业务');
    }
    if (member && (!member.active || target.id !== (member.group?.id || 0) ||
      (member.seat_enabled && !form.seat) || (member.personal_crm.requested && !form.crm))) throw Error('请保留当前小组和已开通的业务');
    if (form.crm && !form.seat) throw Error('申请个人客户管理前请先开启设计师工作台');
    const org = overview.organization;
    if (form.seat && !member?.seat_enabled && !org.unlimited_seats && org.remaining_seats < 1) throw Error('设计师名额已满，请联系平台调整名额');
    return {action:'onboard',user_id:member?.user_id || candidate.user_id,group_id:target.id,seat_enabled:form.seat,request_crm:form.crm};
  }
  if (view === 'role' || view === 'permissions') {
    const fields = validateRole(data);
    if (fields.role === 'supervisor' && step !== 2) throw Error('请先核对主管权限');
    return fields;
  }
  if (view === 'regroup' && member?.active) {
    if (member.role === 'supervisor') throw Error('请先完成主管接任，再调整小组');
    const from = member.group?.id || 0;
    if (!target?.id || target.id === from) throw Error('请选择不同的目标小组');
    return {action:'regroup',user_id:member.user_id,from_group_id:from,group_id:target.id};
  }
  throw Error('当前不可变更，请刷新核对');
}

function makeDraft(data, remove) {
  const fields = changeFields(data,remove);
  const operation = 'org-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2,12);
  return {...fields,operation_id:operation,expected_version:data.overview.organization.governance_version,
    reason:data.form.reason.trim() || actions[fields.action]};
}

module.exports = {initialForm,validateRole,makeDraft};
