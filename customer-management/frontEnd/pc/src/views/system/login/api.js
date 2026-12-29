import request from '@/utils/request'
const { get, post, put, del: _del } = request
const serve = '/iYqueSys'

/**
 * @param {{username:string, password:string, rememberMe?:boolean, code?:string, uuid?:string}} data
 * @returns {Promise<import('@/utils/http').ApiResponse<{token:string}>>}
 */
export const login = (data) => post(`${serve}/login`, data)
/**
 * 获取gitee登录地址
 */
/** @returns {Promise<import('@/utils/http').ApiResponse<{startThreeLogin:boolean, threeLoginUrl:string}>>} */
export const findThreeLoginInfo = () => get(`${serve}/threeLogin/findThreeLoginInfo`)

/**
 * @param {string} code
 * @returns {Promise<import('@/utils/http').ApiResponse<{token:string}>>}
 */
export const giteeLogin = (code) => get(`${serve}/threeLogin/giteeLogin/${code}`)

// 详情
/** @param {import('@/utils/http').Id} id */
export const getDetail = (id) => get(`${serve}/getKeyWordGroupBaseInfo/${id}`)

// 删除
/** @param {import('@/utils/http').Ids} ids */
export const remove = (ids) => _del(`${serve}/batchRemoveKeyWordGroup/${ids}`)

/**
 * 新增
 * id	integer	主键为id且自增
codeName	string	名称
userId	string	员工id,多个使用逗号隔开
userName	string	员工名称,多个使用逗号隔开
skipVerify	boolean	是否免验证:true:免验证 false:需验证
isExclusive	boolean	是否可重复添加: true:可重复添加 false:不可重复添加
tagId	string	标签id,多个使用逗号隔开
tagName	string	标签名,多个使用逗号隔开
weclomeMsg	string	欢迎语
codeState	string	渠道标识
codeUrl	string	活码地址
configId	string	联系方式的配置id
createTime	string	创建时间
updateTime	string	更新时间
delFlag	integer	是否删除标识
 * @returns
 */

// 修改
/** @param {import('@/utils/http').Params} data */
export function update(data) {
  return put(`${serve}/update`, data)
}
