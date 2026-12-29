<script lang="ts">
import { defineComponent, useTemplateRef, type PropType } from 'vue'
import type { FormInstance } from 'element-plus'
import { messageForm, type Message, type MessageForm, type MessageKind, type Recipient } from './models'

type Promotion = {
  promotionEntity?: unknown
  materialType: string
  linkQrUrl?: string
  linkUrl?: string
  linkImgUrl?: string
  linkTitle?: string
  linkDesc?: string
  marketTimeType?: number | string
  marketEndTime?: string
}
function readPromotion(): Promotion | undefined {
  try {
    const value: unknown = JSON.parse(sessionStorage.promotion)
    if (!value || typeof value !== 'object' || !('materialType' in value) || typeof value.materialType !== 'string') return
    for (const [key, field] of Object.entries(value)) {
      if (['marketEndTime', 'linkQrUrl', 'linkUrl', 'linkImgUrl', 'linkTitle', 'linkDesc'].includes(key) &&
          field != null && typeof field !== 'string') return
    }
    return { ...value, materialType: value.materialType }
  } catch {
    return undefined
  }
}

const validateHttp = (_rule: unknown, value: string, callback: (error?: Error) => void) => {
  if (/^https?:\/\//gi.test(value)) {
    callback()
  } else {
    callback(new Error('必须以 http://或 https://开头'))
  }
}
export default defineComponent({
  setup() {
    return {
      formRef: useTemplateRef<FormInstance>('form'),
      contentRef: useTemplateRef<FormInstance>('formCon'),
    }
  },
  name: '',
  components: {},
  props: {
    data: {
      type: Object as PropType<Message>,
      default: () => ({}),
    },
    disabled: {
      type: Boolean,
    },
  },

  data() {
    return {
      // 表单校验
      form: messageForm(this.data),
      rules: Object.freeze({
        msgType: [$sdk.ruleRequiredChange],
        'text.content': [$sdk.ruleRequiredBlur],
        content: [$sdk.ruleRequiredBlur],
        fileUrl: [$sdk.ruleRequiredChange],
        'link.title': [$sdk.ruleRequiredBlur],
        msgTitle: [$sdk.ruleRequiredBlur],
        'link.desc': [$sdk.ruleRequiredBlur],
        'image.picUrl': [$sdk.ruleRequiredBlur],
        sendTime: [$sdk.ruleRequiredBlur],
        'link.url': [$sdk.ruleRequiredBlur, { validator: validateHttp, trigger: 'blur' }],
      }),
      typeDict: {
        text: '文本',
        image: '图片',
        link: '图文',
        // video: '视频',
        // file: '文件',
      },

      dialogVisible: false,
    }
  },
  computed: {},
  watch: {
    data: {
      handler(val: Message) {
        this.form = messageForm(val)
      },
    },
    'form.msgType'(val?: MessageKind) {
      if (!this.disabled && val) {
        this.form[val] = {}
        const posterId = this.$route.query.posterId
        if (typeof posterId === 'string' && val === 'image') this.form.weMessageTemplate.picUrl = posterId
        this.applyPromotion()
      }
    },
  },
  created() {
    const posterId = this.$route.query.posterId
    if (typeof posterId === 'string' && posterId) {
      this.form.weMessageTemplate.msgType = 'image'
      this.form.weMessageTemplate.picUrl = posterId
    }
    this.applyPromotion()
  },
  methods: {
    applyPromotion() {
      if (this.$route.query.isPromotion !== 'true') return
      const promotion = readPromotion()
      if (!promotion) {
        this.msgError('推广资料失效，请重新打开活动')
        return
      }
      const template = this.form.weMessageTemplate
      this.form.promotionEntity = promotion.promotionEntity
      if (promotion.materialType === 'code') {
        template.picUrl = promotion.linkQrUrl
      } else if (promotion.materialType === 'text') {
        template.content = promotion.linkUrl
      } else if (promotion.materialType === 'link') {
        template.picUrl = promotion.linkImgUrl
        template.title = promotion.linkTitle
        template.desc = promotion.linkDesc
        template.linkUrl = promotion.linkUrl
      }
    },
    selectedUser(value: Recipient[]) {
      this.form.toParty = []
      this.form.toPartyName = []
      this.form.toUser = []
      this.form.toUserName = []
      value.forEach((item) => {
        if (item.isParty) {
          // 部门
          this.form.toParty.push(item.userId)
          this.form.toPartyName.push(item.name)
        } else {
          let isInSelectDepart = item.userDepts?.some((e) => value.some((e2) => e2.userId === e.deptId))
          // 人员
          if (!isInSelectDepart) {
            this.form.toUser.push(item.userId)
            this.form.toUserName.push(item.name)
          }
        }
      })
    },
    async submit(status: number) {
      if (this.disabled) return
      const valid = await this.formRef?.validate()
      const contentValid = await this.contentRef?.validate()
      if (!valid || !contentValid) return
      const form: MessageForm = JSON.parse(JSON.stringify(this.form))
      form.users?.forEach(item => {
        if (item.userId) {
          form.toUserName.push(item.name)
          form.toUser.push(item.userId)
        }
      })
      if (form.scopeType == 2 && !form.toParty.concat(form.toUser).length) {
        this.msgError('发送范围不能为空')
        return
      }
      const promoting = this.$route.query.isPromotion === 'true'
      const promotion = promoting ? readPromotion() : undefined
      if (promoting && !promotion) {
        this.msgError('推广资料失效，请重新打开活动')
        return
      }
      if (form.sendType == 2) {
        const sendAt = Date.parse(form.sendTime ?? '')
        if (!Number.isFinite(sendAt) || sendAt <= Date.now()) {
          this.msgError('定时发送时间必须晚于当前时间')
          return
        }
        if (promotion) {
          const mode = promotion.marketTimeType
          const end = Date.parse(promotion.marketEndTime ?? '')
          if (mode == null || !String(mode).trim() || !Number.isFinite(Number(mode)) ||
              (Number(mode) === 0 && !Number.isFinite(end))) {
            this.msgError('无法确认推广有效期，请重新打开活动')
            return
          }
          if (Number(mode) === 0 && sendAt > end) {
            this.msgError('定时发送时间不得晚于活动结束时间 ' + promotion.marketEndTime)
            return
          }
        }
      }
      form.status = status
      this.$emit('submit', form)
    },
  },
})
</script>

<template>
  <div style="margin: 0 20px" :class="disabled && 'detail-form'">
    <!-- 应用消息 -->
    <el-form
      class="mb20"
      v-if="form.agentId"
      ref="form"
      :model="form"
      :rules="rules"
      :disabled="disabled"
      label-width="100px">
      <div class="">
        <div class="title">
          <span>消息设置</span>
          <!-- <span style="font-size: 12px; margin-left: 10px">
            将通过应用
            <span class="theme">【{{ form.agentName }}】</span>
            发送消息
          </span> -->
        </div>

        <el-form-item label="消息标题" prop="msgTitle">
          <el-input v-model="form.msgTitle" placeholder="请输入标题" maxlength="30" show-word-limit></el-input>
        </el-form-item>
        <el-form-item label="发送范围" prop="scopeType">
          <el-radio-group v-model="form.scopeType" class="mr20">
            <el-radio :label="1">全部</el-radio>
            <el-radio :label="2">自定义</el-radio>
          </el-radio-group>
          <template v-if="form.scopeType == 2">
            <SelectStaff v-model="form.users" title="选择员工"></SelectStaff>
          </template>
        </el-form-item>
        <!-- <el-form-item label="发送类型" prop="sendType">
          <el-radio-group v-model="form.sendType">
            <el-radio :label="1">立即发送</el-radio>
            <el-radio :label="2">定时发送</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="发送时间" v-if="form.sendType == 2" v-model="form.sendType" prop="sendTime">
          <el-date-picker
            v-model="form.sendTime"
            type="datetime"
            value-format="YYYY-MM-DD HH:mm:ss"
            placeholder="选择日期时间"
            v-bind="{
              disabledDate(time) {
                let date = new Date()
                return time.getTime() < date.setDate(date.getDate() - 1)
              },
            }"></el-date-picker>
        </el-form-item> -->
      </div>
    </el-form>

    <div class="title">消息内容</div>
    <!-- 机器人消息标题 -->
    <el-form
      class=""
      v-if="form.robotId"
      ref="form"
      :model="form"
      :rules="rules"
      :disabled="disabled"
      label-width="100px">
      <el-form-item label="消息标题" prop="msgTitle">
        <el-input v-model="form.msgTitle" placeholder="请输入标题" maxlength="30" show-word-limit></el-input>
      </el-form-item>
    </el-form>

    <el-form class="" ref="formCon" :model="form" :rules="rules" :disabled="disabled" label-width="100px">
      <el-form-item label="内容类型" prop="msgType">
        <el-radio-group v-model="form.msgType">
          <el-radio v-for="(item, label, index) in typeDict" :key="index" :label="label">
            {{ item }}
          </el-radio>
        </el-radio-group>
      </el-form-item>

      <el-form-item label="文本内容" prop="text.content" v-if="form.msgType === 'text' && form.text">
        <el-input
          v-model="form.text.content"
          type="textarea"
          :autosize="{ minRows: 2, maxRows: 50 }"
          placeholder="请输入内容"
          maxlength="2000"
          show-word-limit></el-input>
      </el-form-item>

      <!-- 图片 -->
      <el-form-item label="图片" prop="image.picUrl" v-else-if="form.msgType === 'image' && form.image">
        <Upload v-model:fileUrl="form.image.picUrl" :maxSize="2" type="image">
          <template #tip><div>支持jpg/jpeg/png格式，图片大小不超过2M</div></template>
        </Upload>
      </el-form-item>

      <!-- 图文 -->
      <template v-else-if="form.msgType === 'link' && form.link">
        <el-form-item label="图文地址" prop="link.url">
          <el-input
            v-model="form.link.url"
            type="text"
            placeholder="请输入图文地址，以http://或https://开头"></el-input>
        </el-form-item>
        <el-form-item label="图文标题" prop="link.title">
          <el-input
            v-model="form.link.title"
            type="text"
            :maxlength="60"
            show-word-limit
            placeholder="请输入图文标题"></el-input>
        </el-form-item>
        <el-form-item label="图文描述" prop="link.desc">
          <el-input
            v-model="form.link.desc"
            type="textarea"
            :maxlength="100"
            show-word-limit
            :autosize="{ minRows: 2, maxRows: 50 }"
            placeholder="请输入"></el-input>
        </el-form-item>
        <el-form-item label="图文封面">
          <Upload v-model:fileUrl="form.link.picUrl">
            <template #tip><div>支持jpg/jpeg/png格式，建议200*200</div></template>
          </Upload>
        </el-form-item>
      </template>

      <el-form-item v-else-if="form.msgType === 'video'" label="上传视频" prop="fileUrl">
        <Upload v-model:fileUrl="form.fileUrl" :maxSize="10" :format="['mp4', 'mov']" type="2">
          <template #tip><div>支持mp4/mov格式，视频大小不超过10M</div></template>
        </Upload>
      </el-form-item>

      <el-form-item v-else-if="form.msgType === 'file'" label="上传文件" prop="fileUrl">
        <Upload v-model:fileUrl="form.fileUrl" :maxSize="20" type="3" :isThree="true">
          <template #tip><div>支持pdf/ppt/word文件，单个文件大小不超过20M</div></template>
        </Upload>
      </el-form-item>
    </el-form>

    <div v-if="!disabled" class="mt20 ar">
      <el-button @click="$emit('submit')">取 消</el-button>
      <el-button type="primary" @click="submit(1)">确 定</el-button>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.theme {
  color: var(--color);
}
.detail-form {
  :deep(.el-input.is-disabled .el-input__inner),
  :deep(.el-textarea.is-disabled .el-textarea__inner) {
    background-color: transparent;
    // border-color: transparent;
    color: inherit;
    cursor: default;
    // &:hover {
    //   border-color: transparent;
    // }
  }
  :deep(.el-radio__input.is-disabled) {
    .el-radio__inner {
      background: var(--bg-white);
      border-color: var(--border-black-9);
      cursor: default;
    }
    + span.el-radio__label {
      color: inherit;
      cursor: default;
    }
    &.is-checked .el-radio__inner {
      background-color: var(--color);
      border-color: var(--color);
      cursor: default;

      &::after {
        background: var(--bg-white);
      }
    }
  }

  // .el-input-number__decrease,
  // .el-input-number__increase,
  // .el-input-group__prepend,
  // .el-input-group__append,
  // .el-icon-arrow-up,
  // .el-input__prefix {
  //   display: none;
  // }
}
</style>
