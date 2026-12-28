<script lang="ts">
import { defineComponent, type PropType } from 'vue'
import { showConfirmDialog, showFailToast, showImagePreview, type UploaderFileListItem } from 'vant'
import { upload as uploadFile, uploadLocation } from '@/api/common'
import { checkImageSize, getFileType, validateFiles, type UploadKind } from '@/utils/upload'

type UploadedFile = UploaderFileListItem & { name?: string; memorySize?: number; myType?: UploadKind }

export default defineComponent({
  name: 'FileUpload',
  props: {
    fileUrl: { type: String, default: '' },
    fileName: { type: String, default: '' },
    imgSize: { type: String, default: '' },
    fileList: { type: Array as PropType<UploadedFile[]>, default: () => [] },
    type: {
      type: String as PropType<UploadKind>,
      default: 'image',
      validator: (value: string) => ['image', 'video', 'file'].includes(value),
    },
    maxSize: Number,
    maxImgPx: Array as PropType<number[]>,
    format: Array as PropType<string[]>,
    accept: { type: String, default: '' },
    multiple: Boolean,
    limit: [Number, String],
  },
  data() {
    const file: { myType?: UploadKind } = {}
    return {
      loading: false,
      fileUrlWatch: this.fileUrl,
      fileNameWatch: this.fileName,
      fileListWatch: [...this.fileList],
      file,
      speed: 0,
      percentage: 0,
    }
  },
  watch: {
    fileUrl(value: string) {
      this.fileUrlWatch = value
    },
    fileName(value: string) {
      this.fileNameWatch = value
    },
    fileList: {
      handler(value: UploadedFile[]) {
        this.fileListWatch = [...value]
      },
      deep: true,
    },
    loading(value: boolean) {
      this.$emit('loadingChange', value)
    },
  },
  computed: {
    acceptAuto() {
      if (this.type === 'image') return 'image/*'
      if (this.type === 'video') return 'video/*'
      return this.format?.map(ext => '.' + ext).join(', ')
    },
  },
  methods: {
    getFileType,
    async handleBeforeUpload(input: File | File[]) {
      const files = Array.isArray(input) ? input : [input]
      this.loading = true
      try {
        validateFiles(files, this.$props, this.fileList.length)
        if (this.maxImgPx) {
          for (const file of files) await checkImageSize(file, this.maxImgPx)
        }
        return input
      } catch (error) {
        this.loading = false
        showFailToast(error instanceof Error ? error.message : '文件校验失败')
        throw error
      }
    },
    async upload(input: UploaderFileListItem | UploaderFileListItem[]) {
      const items = Array.isArray(input) ? input : [input]
      // Vant 已将本地预览写入 v-model。仅把成功取得服务端地址的项回传给表单。
      const completed = [...this.fileList]
      this.loading = true
      try {
        for (const { file } of items) {
          if (!file) throw new Error('请选择文件')
          const form = new FormData()
          form.append('file', file)
          const result = await uploadFile(form)
          this.uploadSuccess(file, uploadLocation(result), completed)
        }
      } catch {
        this.fileListWatch = completed
        this.onError()
      } finally {
        this.loading = false
      }
    },
    uploadSuccess(file: File, url: string, batch?: UploadedFile[]) {
      const completed = batch ?? [...this.fileList]
      const myType = getFileType(file.name)
      const item = { name: file.name, url, memorySize: file.size, myType }
      this.$emit('upSuccess', url)
      if (!this.multiple) {
        this.file = { myType }
        this.fileNameWatch = file.name
        this.fileUrlWatch = url
        this.$emit('update:fileUrl', url)
        this.$emit('update:fileName', file.name)
        this.$emit('update:imgSize', file.size)
      } else {
        completed.push(item)
        this.fileListWatch = [...completed]
        this.$emit('update:fileList', [...completed])
      }
    },
    async remove(index: number) {
      await showConfirmDialog({ title: '提示', message: '确定要删除吗?' })
      this.removeFile(index)
    },
    removeFile(index: number) {
      const list = [...this.fileList]
      list.splice(index, 1)
      this.fileListWatch = list
      this.$emit('update:fileList', list)
      this.$emit('getFileListMove', index)
    },
    onDelete(item: UploadedFile, { index }: { index: number }) {
      if (this.multiple) this.removeFile(index)
      else if (item.file || item.url) {
        this.fileUrlWatch = ''
        this.fileNameWatch = ''
        this.$emit('update:fileUrl', '')
        this.$emit('update:fileName', '')
        this.$emit('update:imgSize', 0)
      }
    },
    handleExceed() {
      showFailToast('最多上传' + this.limit + '张')
      this.loading = false
    },
    onError() {
      this.loading = false
      showFailToast('上传文件失败')
    },
    async checkVideoCode(file: File) {
      const parser = window.MP4Box?.createFile()
      if (!parser) throw new Error('缺少 MP4 解析器')
      const buffer = Object.assign(await file.arrayBuffer(), { fileStart: 0 })
      return new Promise<unknown>((resolve, reject) => {
        parser.onReady = resolve
        parser.onError = reject
        parser.appendBuffer(buffer)
      })
    },
    showView(index: number) {
      showImagePreview({ images: [this.fileUrlWatch], startPosition: index })
    },
  },
})
</script>

<template>
  <div>
    <van-uploader
      class="uploader"
      :accept="accept || acceptAuto"
      v-model="fileListWatch"
      :disabled="loading"
      :multiple="multiple && limit != 1"
      :max-count="limit"
      :before-read="handleBeforeUpload"
      :after-read="upload"
      @delete="onDelete"
    >
      <!--
      :preview-image="false"
      :max-size="maxSize * 1024 * 1024"
      element-loading-text="正在上传..."
        :on-success="onSuccess"
       -->

      <slot>
        <div v-if="!loading && !fileUrlWatch" class="uploader-icon upload-action uploader-size">
          <van-icon name="plus" />
        </div>

        <TransitionGroup>
          <!-- 上传进度条 -->
          <div class="upload-action uploader-size" v-if="loading" :key="1">
            <van-progress
              v-if="percentage"
              class="progress cc"
              type="circle"
              :percentage="percentage"
            ></van-progress>
            <div class="el-loading-spinner">
              <svg viewBox="25 25 50 50" class="circular">
                <circle cx="50" cy="50" r="20" fill="none" class="path"></circle>
              </svg>
            </div>
            <div class="cc" style="margin-top: 35px" v-if="speed">
              {{ speed + 'M/s' }}
            </div>
          </div>

          <!-- 单文件上传的文件展示 -->
          <div v-if="!loading && fileUrlWatch && !multiple" class="upload-item" :key="2">
            <template v-if="file.myType == 'image'">
              <van-image
                v-if="fileUrlWatch"
                ref="image"
                :src="fileUrlWatch"
                class="upload-img upload-img-single uploader-size"
                :preview-src-list="[fileUrlWatch]"
                preview-teleported
                fit="contain"
                @click.stop
              />

              <div class="action-mask" @click.self.stop>
                <van-icon name="search" @click.stop="showView(0)"></van-icon>
                <van-icon name="edit" />
                <!-- <span v-if="action.includes('download')" @click.prevent.stop="download(item)">
              <el-icon-download class="el-icon-download"></el-icon-download>
            </span> -->
                <!-- <span @click.prevent.stop="remove()">
                  <el-icon-delete class="el-icon-delete"></el-icon-delete>
                </span> -->
              </div>
            </template>
            <template v-else-if="file.myType == 'video'">
              <video
                ref="video"
                id="myVideo"
                class="upload-video"
                width="100%"
                controls
                webkit-playsinline="true"
                playsinline="true"
                :autoplay="false"
                :key="fileUrlWatch"
                preload="auto"
              >
                <source :src="fileUrlWatch" type="video/mp4" />
              </video>
              <div class="action-mask" style="height: 30%" @click.self.stop>
                <van-icon name="edit" />
              </div>
            </template>
            <template v-else>
              {{ fileNameWatch || fileUrlWatch }}
              <van-icon name="edit" />
              <!-- a链接用本地视频打不开，视频地址使用远程地址 -->
              <!-- <a @click.stop :href="/\.mp4$/.test(fileNameWatch) ? fileUrl : fileUrlWatch" target="_blank">
                <el-icon-view class="el-icon-view ml10" style="vertical-align: middle"></el-icon-view>
              </a> -->
            </template>
          </div>
        </TransitionGroup>
      </slot>
    </van-uploader>

    <!-- 上传格式，大小等提示语 -->
    <div class="tip">
      <slot name="tip"></slot>
    </div>
  </div>
</template>

<style lang="scss" scoped>
:deep(.uploader) {
  display: inline-block;
  vertical-align: middle;
  .van-upload {
    display: block;
    border-radius: 6px;
    cursor: pointer;
    position: relative;
    overflow: hidden;
  }
}
// 默认组件大小，如需修改，请通过外部重写该类样式
.uploader-size {
  width: 80px;
  height: 80px;
}
.upload-action {
  position: relative;
  text-align: center;
}
.uploader-icon {
  display: flex;
  font-size: 28px;
  align-items: center;
  justify-content: center;
  color: var(--FontBlack6, #666);
  border-radius: 6px;
  border: 1px dashed var(--BorderBlack10, #666);
  transition: all 0.3s;
  &:hover {
    border-color: var(--Color, #666);
    color: var(--Color, #666);
  }
}
.progress {
  overflow: hidden;
}
.upload-img-single {
  border: 1px dashed var(--BorderBlack9);
}
.upload-img {
  display: block;
  border: 1px dashed var(--BorderBlack9, #eee);
  border-radius: 6px;
}
.upload-video {
  display: block;
  width: 300px;
  height: 150px;
  box-sizing: border-box;
  color: var(--FontWhite, #fff);
  background-color: var(--BgBlack);
  position: relative;
  padding: 0;
  font-size: 10px;
  line-height: 1;
  font-weight: normal;
  font-style: normal;
  word-break: initial;
}
.tip {
  margin-top: 10px;
  color: var(--FontBlack7);
  font-size: 12px;
}
.img-item {
  position: relative;
  display: inline-block;
  vertical-align: top;
  margin: 0 10px 10px 0;
  transition: all 0.3s;
}
.action-mask {
  position: absolute;
  display: flex;
  justify-content: space-around;
  // align-items: center;
  padding: 0 30px;
  width: 100%;
  height: 100%;
  left: 0;
  top: 0;
  cursor: pointer;
  text-align: center;
  // opacity: 0;
  font-size: 20px;
  transition: opacity 0.3s;
  // background-color: var(--bg-black-5);
  z-index: 1;
}
.icon-img-delete {
  position: absolute;
  top: 0;
  right: 0;
  width: 14px;
  height: 14px;
  background-color: rgba(0, 0, 0, 0.7);
  border-radius: 0 0 0 12px;
  .van-icon-cross {
    position: absolute;
    top: -2px;
    right: -2px;
    color: #fff;
    font-size: 16px;
    transform: scale(0.5);
  }
}
.upload-item {
  &:hover {
    .action-mask {
      opacity: 1;
    }
  }
}

.file-item {
  width: 100%;
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin: 0 0 10px;
  font-size: 12px;
  .icon {
    font-size: 20px;
    margin-left: 5px;
  }
}
</style>
