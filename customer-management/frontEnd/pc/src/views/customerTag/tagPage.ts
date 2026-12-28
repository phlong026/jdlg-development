import { defineComponent, useTemplateRef } from 'vue'
import { isAxiosError } from 'axios'
import type { Id } from '@/utils/http'
import AddTag from '@/components/AddTag.vue'
import { Edit, Delete, MagicStick } from '@element-plus/icons-vue'

type Tag = { name: string; id?: Id }
export type TagGroup = { groupId?: Id; groupName: string; weTags: Tag[]; groupTagType: 1 | 2 }
export type Prompt = { prompt: string; groupCount: number; tagCountPerGroup: number }
export type AiGroup = { groupName?: string; tags?: Tag[]; showAddInput?: boolean; newTagName?: string }
type TagApi = typeof import('../groupTag/api') & { sync?: typeof import('./api').sync }

export function tagPage(api: TagApi, groupTagType: 1 | 2) {
  return defineComponent({
    components: { AddTag, Edit, Delete, MagicStick },
    setup() {
      return { tableRef: useTemplateRef<{ getList(page?: number): void }>('rct') }
    },
    data() {
      const form: TagGroup = { groupName: '', weTags: [], groupTagType }
      const aiResult: AiGroup[] = []
      return {
        api,
        loading: false,
        dialogVisible: false,
        groupTagType,
        form,
        // 添加标签输入框
        newInput: '',
        // 添加标签显隐
        newInputVisible: false,
        // 表单验证规则
        rules: Object.freeze({
          groupName: [{ required: true, message: '必填项', trigger: 'blur' }],
        }),
        // 非多个禁用
        multiple: true,
        // AI生成标签相关
        aiDialogVisible: false,
        aiPrompt: '',
        aiLoading: false,
        aiResult,
        // AI生成配置
        aiConfig: {
          groupCount: 2, // 默认生成2个标签组
          tagCountPerGroup: 3 // 默认每组3个标签
        }
      }
    },
    computed: {},
    created() {},
    methods: {
      async syncTag() {
        if (!api.sync) return
        this.$store.loading = true
        try {
          await api.sync()
          this.msgSuccess('后台开始同步数据，请稍后关注进度')
          this.tableRef?.getList()
        } finally {
          this.$store.loading = false
        }
      },
      edit(data?: TagGroup) {
        this.form = JSON.parse(JSON.stringify({ groupName: '', weTags: [], ...data, groupTagType }))
        this.dialogVisible = true
      },
      // AI生成标签相关方法
      openAiDialog() {
        this.aiDialogVisible = true
        this.aiPrompt = ''
        this.aiResult = []
      },
      // 使用示例需求描述
      useExamplePrompt(example: string) {
        this.aiPrompt = example
        this.msgInfo('已填充示例需求描述，请根据实际情况修改')
      },
      // 编辑标签组名称
      editTagGroupName(groupIndex: number, currentName?: string) {
        this.$prompt(
          '请输入新的标签组名称',
          '编辑标签组名称',
          {
            confirmButtonText: '确定',
            cancelButtonText: '取消',
            inputValue: currentName || `标签组${groupIndex + 1}`,
            inputValidator: (value: string) => {
              if (!value) {
                return '标签组名称不能为空'
              }
              return true
            }
          }
        ).then(({ value }) => {
          if (this.aiResult[groupIndex]) {
            this.aiResult[groupIndex].groupName = value
            this.msgSuccess('标签组名称修改成功')
          }
        }).catch(() => {
          // 取消编辑
        })
      },
      // 编辑标签名称
      editTagName(groupIndex: number, tagIndex: number, currentName: string) {
        this.$prompt(
          '请输入新的标签名称',
          '编辑标签名称',
          {
            confirmButtonText: '确定',
            cancelButtonText: '取消',
            inputValue: currentName,
            inputValidator: (value: string) => {
              if (!value) {
                return '标签名称不能为空'
              }
              return true
            }
          }
        ).then(({ value }) => {
          const tag = this.aiResult[groupIndex]?.tags?.[tagIndex]
          if (tag) {
            tag.name = value
            this.msgSuccess('标签名称修改成功')
          }
        }).catch(() => {
          // 取消编辑
        })
      },
      // 删除标签
      deleteTag(groupIndex: number, tagIndex: number) {
        this.$confirm('确定要删除这个标签吗？', '提示', {
          confirmButtonText: '确定',
          cancelButtonText: '取消',
          type: 'warning'
        }).then(() => {
          const tags = this.aiResult[groupIndex]?.tags
          if (tags) {
            tags.splice(tagIndex, 1)
            this.msgSuccess('标签删除成功')
          }
        }).catch(() => {
          // 取消删除
        })
      },
      // 显示添加标签输入框
      showAddTagInput(groupIndex: number) {
        if (this.aiResult[groupIndex]) {
          this.aiResult[groupIndex].showAddInput = true
          this.aiResult[groupIndex].newTagName = ''
        }
      },
      // 添加新标签
      addTag(groupIndex: number) {
        if (this.aiResult[groupIndex]) {
          const tagGroup = this.aiResult[groupIndex]
          const newTagName = tagGroup.newTagName && tagGroup.newTagName.trim()

          if (!newTagName) {
            this.msgError('标签名称不能为空')
            return
          }

          // 检查标签是否已存在
          if (tagGroup.tags && Array.isArray(tagGroup.tags)) {
            const isExist = tagGroup.tags.some(tag => tag.name === newTagName)
            if (isExist) {
              this.msgError('标签名称已存在')
              return
            }
          } else {
            tagGroup.tags = []
          }

          tagGroup.tags.push({ name: newTagName })
          tagGroup.showAddInput = false
          tagGroup.newTagName = ''
          this.msgSuccess('标签添加成功')
        }
      },
      async generateTagsByAi() {
        if (!this.aiPrompt) {
          this.msgError('请输入生成标签的需求描述')
          return
        }

        this.aiLoading = true
        try {
          // 调用后端AI生成标签API，传递配置参数
          const response = await this.api.generateTagsByAi({
            prompt: this.aiPrompt,
            groupCount: this.aiConfig.groupCount,
            tagCountPerGroup: this.aiConfig.tagCountPerGroup
          })
          this.aiResult = response.data || []
          this.msgSuccess('AI生成标签成功')
        } catch (error) {
          this.msgError('AI生成标签失败，请重试')
          console.error('AI生成标签失败:', error)
        } finally {
          this.aiLoading = false
        }
      },
      async confirmAiResult() {
        if (this.aiResult.length === 0) {
          this.msgError('暂无生成的标签结果')
          return
        }

        // 整批预检，避免前面的分组已写入后才发现后面的分组为空。
        const groups = []
        for (const group of this.aiResult) {
          const tags = group?.tags
          if (!Array.isArray(tags) || !tags.length || tags.some(tag => typeof tag?.name !== 'string' || !tag.name.trim())) {
            this.msgError('请为每个标签组添加有效标签')
            return
          }
          groups.push({ groupName: group.groupName, tags })
        }
        this.loading = true
        try {
          // 遍历AI生成的标签组，创建每个标签组
          for (const tagGroup of groups) {
            const formData = {
              groupName: tagGroup.groupName || `AI生成标签组_${Date.now()}`,
              weTags: tagGroup.tags.map(tag => ({ name: tag.name })),
              groupTagType: this.groupTagType
            }
            const response = await this.api.add(formData)
            // 检查响应状态
            if (response.code !== 200) {
              this.msgError(`创建标签组失败: ${response.msg || '未知错误'}`)
              return // 停止后续操作，保持弹框不消失
            }
          }

          this.msgSuccess('AI生成标签组创建成功')
          this.aiDialogVisible = false
          // 刷新标签组列表
          this.tableRef?.getList()
        } catch (error) {
          const detail = isAxiosError<{ msg?: string }>(error) ? error.response?.data?.msg : undefined
          const message = detail || (error instanceof Error && error.message) || '未知错误'
          this.msgError(`创建标签组失败: ${message}`)
          console.error('创建标签组失败:', error)
        } finally {
          this.loading = false
        }
      },
    },
  })
}
