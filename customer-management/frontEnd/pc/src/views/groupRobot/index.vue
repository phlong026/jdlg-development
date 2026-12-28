<script lang="ts">
import { defineAsyncComponent, defineComponent, useTemplateRef } from 'vue'
import type { FormInstance } from 'element-plus'
import type { Id } from '@/utils/http'
import { robotPage, type Message, type Robot } from './models'
import { getList, save, remove, appMsg } from './api'

export default defineComponent({
  setup() {
    return {
      formRef: useTemplateRef<FormInstance>('form'),
    }
  },
  components: {
    HistoryMsg: defineAsyncComponent(() => import('./HistoryMsg.vue')),
    MsgForm: defineAsyncComponent(() => import('./MsgForm.vue')),
  },
  props: {},
  data() {
    const form: Partial<Robot> = {}
    const list: Robot[] = []
    const formMsg: Message = {}
    return {
      form,
      list,
      dialogVisible: false,
      disabled: false,
      loading: false,
      rules: Object.freeze({
        title: [{ required: true, message: '必填项', trigger: 'blur' }],
        webHookUrl: [{ required: true, message: '必填项', trigger: 'blur' }],
      }),

      formMsg,
      disabledMsg: false,
      dialogVisibleHistoryMsg: false,
      dialogVisibleSendMsg: false,
    }
  },
  watch: {},
  computed: {},
  created() {
    this.getList()

    this.$store.setBusininessDesc(`<div>通过群机器人给内部群发送消息，通知员工</div> `)
  },
  mounted() {},
  methods: {
    getList() {
      this.loading = true
      return getList()
        .then(response => {
          const page = robotPage(response)
          this.list = page.list
        })
        .finally(() => {
          this.loading = false
        })
    },
    edit(data?: Robot, type?: string) {
      this.form = Object.assign({}, data || {})
      this.dialogVisible = true
      type || !data ? (this.disabled = false) : (this.disabled = true)
      this.$nextTick(() => {
        this.formRef?.clearValidate()
      })
    },
    async submit() {
      if (!await this.formRef?.validate()) return
      await save(this.form)
      this.msgSuccess('操作成功')
      this.dialogVisible = false
      return this.getList()
    },
    remove(id: Id) {
      this.$confirm('是否确认删除？该操作不可撤销，请谨慎操作。', {
        title: '警告',
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning',
      })
        .then(function () {
          return remove(id)
        })
        .then(() => {
          this.getList()
          this.msgSuccess('删除成功')
        })
    },

    openHistory(data: Message) {
      this.disabledMsg = true
      this.formMsg = data
      this.dialogVisibleSendMsg = true
    },
    async submitSendMsg(form?: Message) {
      if (this.disabledMsg) return
      if (!form) {
        this.dialogVisibleSendMsg = false
        return
      }
      if (!form.msgType) return this.msgError('请选择内容类型')
      const msgType = form.msgType
      const payload = { ...form, robotSubList: [{ msgType, [msgType]: form[msgType] }] }
      delete payload[msgType]
      delete payload.msgType
      await appMsg.add(payload)
      this.msgSuccess('操作成功')
      this.dialogVisibleSendMsg = false
    },
  },
})
</script>

<template>
  <div>
    <ul v-loading="loading" class="list-wrap">
      <li v-for="(item, index) of list" :key="index" class="list">
        <div class="list-item">
          <div class="title blod toe">{{ item.title }}</div>
          <div class="desc mt10">
            {{ item.webHookUrl }}
          </div>
          <!-- <el-button  type="primary" plain @click="sync(item)">同步</el-button> -->
          <div class="list-action fxbw">
            <el-button
              text
              @click=";(formMsg = { robotId: item.id }), (disabledMsg = false), (dialogVisibleSendMsg = true)">
              发送消息
            </el-button>
            <el-button text @click=";(formMsg = { robotId: item.id }), (dialogVisibleHistoryMsg = true)">
              历史消息
            </el-button>
            <el-button text @click="edit(item)">编辑</el-button>
            <el-button text @click="remove(item.id)">删除</el-button>
          </div>
        </div>
      </li>
      <li class="list" @click="edit()">
        <div class="ac flex aic cp theme list-item" style="justify-content: center">
          <el-icon-plus class="el-icon-plus"></el-icon-plus>
          添加机器人
        </div>
      </li>
    </ul>

    <!-- 编辑，添加弹窗 -->
    <el-drawer :title="form.id ? '编辑' : '添加'" v-model="dialogVisible" :close-on-click-modal="false" size="580px">
      <el-form ref="form" label-position="right" :model="form" :rules="rules" label-width="90px">
        <el-form-item label="群名称" prop="title">
          <el-input v-model="form.title" placeholder="请输入群名称"></el-input>
          <!-- <div class="dialog-tip">如何获取：企微后台->应用管理->自建应用详情->AgentId</div> -->
        </el-form-item>
        <el-form-item label="WebHook" prop="webHookUrl">
          <el-input v-model="form.webHookUrl" placeholder="请输入WebHook URL"></el-input>
          <div class="dialog-tip">如何获取：企业微信内部群 -> 开启群机器人 -> 复制地址</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <div>
          <el-button @click="dialogVisible = false">取 消</el-button>
          <el-button type="primary" @click="submit">确 定</el-button>
        </div>
      </template>
    </el-drawer>

    <!-- 历史消息 弹窗 -->
    <el-drawer title="历史消息" v-model="dialogVisibleHistoryMsg" :close-on-click-modal="false">
      <HistoryMsg
        :id="formMsg.robotId"
        v-if="dialogVisibleHistoryMsg && formMsg.robotId != null"
        ref="historyMsg"
        @edit="openHistory" />
    </el-drawer>

    <!-- 编辑/详情发送消息 弹窗 -->
    <el-drawer title="发送消息" v-model="dialogVisibleSendMsg" :close-on-click-modal="false">
      <MsgForm v-if="dialogVisibleSendMsg" :data="formMsg" :disabled="disabledMsg" @submit="submitSendMsg" />
    </el-drawer>
  </div>
</template>

<style lang="scss" scoped>
.theme {
  color: var(--color);
}
.list-wrap {
  display: flex;
  flex-wrap: wrap;
  line-height: 20px;
  .list {
    width: 33.3%;
    overflow: hidden;
  }
  .list-item {
    height: 128px;
    padding: 20px 20px;
    border: 1px solid var(--border-black-9);
    margin: 0 20px 20px 0;
    background: var(--bg-white);
    border-radius: 6px;
    .title {
      font-size: 16px;
    }
    .desc {
      color: var(--font-black-8);
      height: 40px;
      overflow: hidden;
      text-overflow: ellipsis;
      word-break: break-all;
    }
  }
}

.dialog-tip {
  color: var(--font-black-6);
  font-size: 12px;
}
</style>
