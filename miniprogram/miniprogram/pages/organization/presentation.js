'use strict';

const titles = {
  home: '机构管理', info: '机构资料与名额', mine: '我的权限', tree: '组织架构', group: '小组管理',
  create: '新增小组', rename: '编辑小组', members: '成员管理', member: '成员详情', edit: '编辑成员',
  add: '添加成员', roles: '角色与权限', role: '设置角色', permissions: '主管权限',
  exit:'交接与停用', regroup: '调整小组', events: '变更记录',
};
const roleLabels = { boss: '机构负责人', supervisor: '本组主管', member: '普通成员' };
const permissionLabels = {
  view: '查看客户', assign: '分配客户', remind: '站内催办', transfer: '转交客户', approve: '成交与归档审批',
  handover: '离职交接', organization_manage: '机构管理',
};
const descriptions = {
  assign: '分配本组待处理客户', remind: '提醒本组设计师按时跟进', transfer: '仅允许在本组内转交',
  approve: '处理本组成员提交的申请', handover: '仅限获授权的机构负责人',
};
const actions = {
  handover:'离职交接', employment_status:'在职状态变更',
  group_create: '新增小组', group_rename: '修改组名', group_remove: '移除小组',
  profile: '修改机构资料', onboard: '添加成员或开通业务', role: '调整管理角色', replace: '更换主管',
  regroup: '调整小组', member_regroup: '调整小组', organization_permission_revoke: '平台调整机构权限', permission_revoked: '主管权限已收回',
  organization_authorize: '平台授权', organization_owner_replace: '更换机构负责人',
  organization_suspend: '暂停机构授权', organization_resume: '恢复机构授权',
};
const roleKeys = ['', 'boss', 'supervisor', 'member'];
const statusKeys = ['active', 'pending', 'disabled'];
const list = v => Array.isArray(v) ? v : [];
const id = value => Number.isSafeInteger(Number(value)) && Number(value) > 0 ? Number(value) : 0;
const permissionText = permissions => Object.keys(permissionLabels)
  .filter(key => list(permissions).includes(key)).map(key => permissionLabels[key]).join('、');
const pad = n => String(n).padStart(2, '0');
function beijing(value, exclusive = false) {
  const time = typeof value === 'number' ? value : Date.parse(value || '');
  if (!Number.isFinite(time)) return '';
  const d = new Date(time + 28800000 - (exclusive ? 1 : 0));
  return [d.getUTCFullYear(),pad(d.getUTCMonth()+1),pad(d.getUTCDate())].join('-') +
    ' ' + [pad(d.getUTCHours()),pad(d.getUTCMinutes()),pad(d.getUTCSeconds())].join(':');
}
const day = (value, exclusive) => beijing(value,exclusive).slice(0,10);
const dateLabel = (value, exclusive) => day(value,exclusive).split('-').join('.') || '待核对';
const masked = phone => String(phone || '').includes('*') ? String(phone) : '';
function person(data) {
  if (!id(data?.user_id)) throw Error('成员资料暂不可用，请重新核对');
  const {user_id, nickname, title, group, employment_status, role, certified, seat_enabled, appointment, personal_crm} = data;
  const active = employment_status === 'active';
  const permissions = list(appointment?.permissions).filter(k => Object.hasOwnProperty.call(permissionLabels,k));
  const personal = personal_crm || {};
  const crmText = personal.eligible ? '已开通 · 仅本人客户' : !personal.requested ? '未申请'
    : !seat_enabled ? '工作台未开通' : !certified ? '待完成设计师认证'
    : !personal.bound ? '待平台核对顾问绑定' : '暂不可用，请联系平台核对';
  const management = active && appointment && (role === 'boss' || role === 'supervisor');
  return {
    user_id, nickname: nickname || '成员 ' + user_id, title: title || '', initial: Array.from(nickname || '人')[0],
    phone_masked: masked(data.phone_masked), certified: certified === true, seat_enabled: seat_enabled === true,
    employment_status, active, role, roleLabel: roleLabels[role] || '普通成员', crmText,
    personal_crm: { requested: !!personal.requested, eligible: !!personal.eligible, bound: !!personal.bound },
    seatText: !active ? '已停用' : !seat_enabled ? '不占名额' : personal.requested && !personal.eligible ? '待核对' : '已启用',
    group: group && id(group.id) ? { id:group.id, name:group.name } : null, groupName: group?.name || '未分组',
    permissions, permissionText: permissionText(permissions) || '无管理动作',
    expiresAt: appointment?.expires_at || '', expires: day(appointment?.expires_at,true), expiry: dateLabel(appointment?.expires_at,true),
    managementGroupId:management && role === 'supervisor' ? id(appointment.group_id) : 0,
    management: !!management, scope: !management ? '无团队管理权限'
      : role === 'boss' ? '全机构' : appointment.group_name || '本组',
    grant: !management ? '无有效管理任命' : role === 'boss' ? '平台指定' : '机构负责人授权',
    canActivate: active && role !== 'boss' && (!seat_enabled || !personal.requested),
  };
}
// The roster only checks local binding. The detail endpoint also verifies
// the current CRM advisor session before reporting access.
function directoryPerson(raw) {
  const p = person(raw);
  const {requested,bound} = p.personal_crm;
  p.personal_crm = {requested,bound};
  p.crmText = bound ? '已绑定 · 详情核验可用性' : requested ? '待核对顾问绑定' : '';
  return p;
}
function candidate(raw, expected) {
  if (raw?.status === 'conflict') return {status:'conflict', note:'账号关系待核对，请联系平台处理。'};
  const {status,user_id,nickname,phone_masked,certified,title} = raw || {};
  const notes = {active:'已在职，请在成员详情核对现有业务。', disabled:'已停用，请联系平台复核原有关系。', available:'核对账号后再设置业务，确认前不占名额。'};
  if (id(user_id) !== expected || !Object.hasOwnProperty.call(notes,status)) throw Error('账号信息有变化，请重新核对');
  return {status,user_id,nickname,phone_masked:masked(phone_masked),certified:!!certified,title,note:notes[status]};
}
function permissionOptions(policy, form) {
  return Object.keys(descriptions).map(key => {
    const locked = key === 'handover' || !list(policy?.owner_permissions).includes(key)
      || !list(policy?.supervisor_permissions).includes(key);
    return {key, locked, enabled: !locked && !!form[key], name:permissionLabels[key],
      description: locked && key !== 'handover' ? '平台未授权或已收回，当前不可授予' : descriptions[key]};
  });
}
function eventRow(raw) {
  const {business_no,action_type,target_user_id,reason,created_at} = raw;
  const before = list(raw.before?.permissions);
  const after = list(raw.after?.permissions);
  return {
    business_no, action_type, target_user_id:id(target_user_id), reason:reason || '机构授权或成员信息有变更',
    title:actions[action_type] || '机构变更', at:beijing(created_at), before:permissionText(before),
    after:permissionText(after), removed:permissionText(before.filter(key => !after.includes(key))),
  };
}
function presentOverview(data, org) {
  const {organization:o, summary, owner, policy, me} = data;
  if (id(o?.id) !== id(org.organization_id) || (id(org.user_id) && id(org.user_id) !== id(me?.user_id))) {
    throw Object.assign(Error('当前机构已变更'),{statusCode:403});
  }
  if (!Array.isArray(data.groups) || !id(o.governance_version) || !Number.isInteger(summary?.active_people)
    || !Number.isInteger(o.used_seats) || (!o.unlimited_seats && (!Number.isInteger(o.seat_limit) || !Number.isInteger(o.remaining_seats)))) {
    throw Error('机构资料暂不可用，请下拉刷新');
  }
  const groups = data.groups.map(g => ({id:g.id, name:g.name, version:g.version, member_count:g.member_count,
    supervisor_user_id:id(g.supervisor_user_id), supervisor_name:g.supervisor_name || '', expanded:false, rows:[]}));
  return {
    overview:{organization:o, summary, owner, policy, me:person(me)},
    expiry:dateLabel(o.expires_at,true), starts:dateLabel(o.starts_at), ownerExpiry:dateLabel(owner?.expires_at,true),
    maxDay:day(Date.parse(o.expires_at) - 86399999), today:day(Date.now()), groups, groupOptions:[{id:0,name:'未分组'},...groups],
    supervisorCount:groups.filter(g => g.supervisor_user_id).length,
    groupNames:groups.map(g => g.name).join('、') || '暂未设置小组',
    capacity:o.unlimited_seats ? '已用 ' + o.used_seats + ' · 不限名额' : '已用 ' + o.used_seats + ' / ' + o.seat_limit,
    percent:o.seat_limit > 0 ? Math.min(100, Math.round(100 * o.used_seats / o.seat_limit)) : 0,
    ownerPermissions:permissionText(policy?.owner_permissions), supervisorPermissions:permissionText(policy?.supervisor_permissions),
  };
}
module.exports = { titles, roleLabels, roleKeys, statusKeys, actions, id, day, person, directoryPerson, candidate, permissionOptions, eventRow, presentOverview };
