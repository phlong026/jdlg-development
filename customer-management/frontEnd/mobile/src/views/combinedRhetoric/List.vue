<script setup lang="ts">
import { getList } from './api'
import { useMaterials } from '../chat/material'
import type { Material } from '../chat/api'

defineOptions({ name: 'ScriptMaterialList' })
const props = defineProps({ mediaType: { type: String, required: true } })
const { prsl, query, groupList, groupIndex, getListCategory, switchGroup, search, send, showPopup }
  = useMaterials(props.mediaType, true)

const isPC = !navigator.userAgent.includes('Mobile')
function sendOnece(data: { scriptSubs: Material[] }) {
  return Promise.all(data.scriptSubs.map(item => send(item)))
}

defineExpose({ search, getListCategory, send, switchGroup, showPopup, prsl, groupList, groupIndex, query, getList, sendOnece })
</script>

<template>
  <div class="flex h-[calc(100vh-110px)] mt10">
    <div class="item-list">
      <div
        class="item"
        v-for="(group, key) in groupList"
        :class="{ active: groupIndex == key }"
        :key="group.id"
        @click="switchGroup(key, group)">
        <div class="name">{{ group.name }}</div>
      </div>
    </div>
    <PullRefreshScrollLoadList class="flex-auto" ref="prsl" :request="getList" :params="query">
      <template #list="{ list }">
        <div class="mx-[10px]">
          <div class="talkCard" v-for="(talkitem, index1) in list" :key="index1">
            <div class="talkItem">
              <span>{{ talkitem.title }}</span>
              <div class="action" @click="sendOnece(talkitem)" v-if="isPC">一键发送</div>
            </div>
            <div v-for="(item, index) in talkitem.scriptSubs" class="itemList overflow-auto" :key="index">
              <div class="content bfc-o" @click="showPopup(item)">
                <div class="title" v-if="item.title">{{ item.title }}</div>
                <!-- 文本 -->
                <p class="text" v-if="item.text?.content">{{ item.text?.content }}</p>
                <!-- 图片 -->
                <template v-if="item.image">
                  <van-image v-if="item.image?.picUrl" :src="item.image?.picUrl" />
                  <div class="icon-style" v-else>
                    <svg-icon class="icon-style" name="pic"></svg-icon>
                  </div>
                </template>
                <!-- 图文 -->
                <div class="centerStyle" v-else-if="item.link">
                  <van-image :src="item.link?.picUrl" v-if="item.link?.picUrl" />
                  <div class="icon-style" v-else>
                    <svg-icon class="icon-style" name="imgText"></svg-icon>
                  </div>
                  <div class="contentStyle">{{ item.link?.desc }}</div>
                </div>
              </div>
              <div class="action float-right" @click="send(item)">发送</div>
            </div>
          </div>
        </div>
      </template>
    </PullRefreshScrollLoadList>
  </div>
</template>

<style lang="scss" scoped>
.item-list {
  flex: none;
  width: 30%;
  background-color: #fff;
  padding-top: 15px;
  display: flex;
  flex-direction: column;
  overflow-x: hidden;
  overflow-y: auto;
  border-radius: 4px;
  .item {
    cursor: pointer;
    display: flex;
    justify-content: space-between;
    align-items: center;
    color: rgba(0, 0, 0, 0.6);
    height: 40px;
    padding-left: 20px;
    .name {
      overflow: hidden;
      white-space: nowrap;
      text-overflow: ellipsis;
    }
    &:hover,
    &.active {
      border-left: 2px solid var(--Color);
      color: var(--Color);
      background: var(--ColorLight10);
      // opacity: 0.8;
      border-radius: 2px;
    }
  }
}

.talkCard {
  background-color: var(--BgWhite, #fff);
  padding: 10px;
  border-radius: 4px;
  .talkItem {
    display: flex;
    justify-content: space-between;
    & + & {
      margin-top: 10px;
    }
  }
}
.icon-style {
  width: 50px;
  height: 50px;
  margin-right: 6px;
}
.itemList {
  background-color: var(--BgBlack10, #ddd);
  padding: 10px;
  border-radius: 4px;
  margin-top: 10px;
}
.content {
  .van-image,
  .video {
    width: 50px;
    height: 50px;
    border-radius: var(--RadiusSmall, 4px);
    overflow: auto;
    margin: 0 10px 5px 0;
    border: 1px solid #eee;
  }
  .text {
    font-size: 12px;
    color: #000;
    // word-break: break-all;
    width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    display: -webkit-box;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    margin-bottom: 6px;
    white-space: pre-line;
  }
}
.time {
  margin-left: 5px;
}
.title {
  font-weight: 700;
  font-size: 12px;
  color: #333;
  line-height: 18px;
  width: 100%;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  margin-bottom: 6px;
}
.centerStyle {
  display: flex;
  width: 100%;
  justify-content: space-between;
}
.contentTitle {
  font-weight: 700;
  font-size: 12px;
  color: #333;
  line-height: 18px;
  width: calc(100% - 60px);
  // white-space: nowrap;
  // overflow: hidden;
  // text-overflow: ellipsis;
  // margin-bottom: 6px;
  overflow: hidden;
  text-overflow: ellipsis;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  // margin-top: 20px;
  align-items: top;
}
.contentStyle {
  font-size: 12px;
  color: #aaaaaa;
  width: calc(100% - 60px);
  overflow: hidden;
  text-overflow: ellipsis;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  // margin-top: 20px;
  align-items: top;
}
.popText {
  padding: 20px;
  width: 300px;
  .popTitle {
    color: #000;
    font-size: 14px;
    width: 90%;
    // margin-top: 20px;
    margin-bottom: 20px;
    line-height: 18px;
  }
  .popContent {
    width: 100%;
    max-height: 300px;
    min-height: 40px;
    overflow-y: auto;
    color: #333;
    font-size: 14px;
    line-height: 18px;
    white-space: pre-line;
  }
}
.popPic {
  padding: 40px;
}
.action {
  height: 20px;
  padding: 0 13px;
  font-size: 12px;
  background-color: var(--Color);
  border-radius: 10px;
  color: #fff;
  line-height: 20px;
  text-align: center;
}
</style>
