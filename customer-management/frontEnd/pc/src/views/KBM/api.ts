import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, delt: _del } = request

const service = '/knowledge'

/** 列表
 * @param {*} params
kname,string,false,,,知识库名称
 */
export const getList = (data?: Params) => get(`${service}/findKnowledgeByPage`, data)

/**
 *
 * @returns 获取所有知识库
 */

export const getKnowledgeAll = () => get<{ id: Id; kname: string }[]>(`${service}/findAll`)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/remove/${ids}`)

/** 新增
{
    "kname": "string",
    "description": "string",
    "knowledgeSeparator": "string",
    "questionSeparator": "string",
    "overlapChar": "string",
    "retrieveLimit": "string",
    "textBlockSize": "string"
}
 * @returns
 */
export const save = (data: Params) => post(`${service}/save`, data)

export const upload = (data: FormData) => post(`${service}/attach/upload`, data)

/** 查询知识附件信息列表
 * @param {*} params
kid,string,知识库主键id
 */
export const getListDetail = (data: Params & { kid: Id }) => get(`${service}/detail/${data.kid}`, data)

/** 删除知识库附件
 * @param {*} docId 知识库附件主键id
 */
export const delAttach = (docId: Id) => _del(`${service}/attach/remove/${docId}`)

/** 查询知识附件片段
 * @param {*} params
docId string  知识库附件文档id
 */
export const getListFragment = (data: Params & { docId: Id }) => get(`${service}/fragment/list/${data.docId}`, data)
