<script lang="ts">
import * as api from './api'
import { tagPage } from '../customerTag/tagPage'

export default tagPage(api, 1)
</script>
<template>
  <div class="customerTag">
    <RequestChartTable ref="rct" :request="api.getList" searchBtnType="icon">
      <template #query="{ query }">
        <BaInput label="标签组名称" prop="groupName" v-model="query.groupName"></BaInput>
      </template>

      <template #operate="{ goRoute }">
        <el-button type="primary" @click="edit()">新建标签组</el-button>
        <el-button
          type="success"
          style="margin-left: 10px; padding: 12px 20px; font-size: 14px;"
          @click="openAiDialog"
          class="ai-button">
          <template #icon>
            <MagicStick />
          </template>
          <template #default>
            <span>AI客户标签生成</span>
          </template>
        </el-button>
      </template>

      <template #operation="{ goRoute, apiConfirm }">
        <div class="flex justify-between">
          <ButtonSync @click="syncTag">同步企微标签</ButtonSync>

          <el-button type="danger" plain @click="apiConfirm(api.del)">批量删除</el-button>
        </div>
      </template>

      <template #table="{ apiConfirm, goRoute }">
        <el-table-column label="标签组" align="center" prop="groupName" />
        <el-table-column label="标签" align="center" prop="weTags">
          <template #default="{ row }">
            <div v-if="row.weTags">
              <TagEllipsis :list="row.weTags"></TagEllipsis>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="操作" align="center">
          <template #default="{ row, index }">
            <el-button text @click="edit(row)">编辑</el-button>
            <el-button text @click="apiConfirm(api.del, row.groupId)">删除</el-button>
          </template>
        </el-table-column>
      </template>
    </RequestChartTable>

    <!-- 弹窗 -->
    <AddTag
      v-model:visible="dialogVisible"
      :form="form"
      :key="Number(dialogVisible)"
      @success="tableRef?.getList(form.groupId ? undefined : 1)"
      module="customerTag" />

    <!-- AI生成标签对话框 -->
    <el-dialog
      v-model="aiDialogVisible"
      title="AI客户标签智能生成"
      width="600px"
      append-to-body
      :close-on-click-modal="false"
      :loading="loading">
      <el-form>
        <el-form-item label="需求描述">
          <el-input
            type="textarea"
            v-model="aiPrompt"
            :rows="4"
            placeholder="请描述您的标签需求，例如：我需要做母婴产品的客户分层"
            maxlength="200"
            show-word-limit></el-input>
          <div class="prompt-tips" style="margin-top: 8px; font-size: 12px; color: #909399;">
            <p>提示：请简洁描述您的需求，明确行业、用途和目标群体</p>
            <div class="prompt-examples" style="margin-top: 12px;">
              <p style="font-weight: 500; margin-bottom: 8px;">💡 推荐示例：</p>
              <div class="example-tags" style="display: flex; flex-wrap: wrap; gap: 10px;">
                <el-tag
                  size="small"
                  type="info"
                  @click="useExamplePrompt('我需要做母婴产品的客户分层')"
                  style="cursor: pointer; padding: 6px 12px; font-size: 13px; border-radius: 4px; transition: all 0.3s;">
                  母婴产品客户分层
                </el-tag>
                <el-tag
                  size="small"
                  type="info"
                  @click="useExamplePrompt('我需要为电子产品做用户画像标签')"
                  style="cursor: pointer; padding: 6px 12px; font-size: 13px; border-radius: 4px; transition: all 0.3s;">
                  电子产品用户画像
                </el-tag>
                <el-tag
                  size="small"
                  type="info"
                  @click="useExamplePrompt('我需要做电商平台的营销活动标签')"
                  style="cursor: pointer; padding: 6px 12px; font-size: 13px; border-radius: 4px; transition: all 0.3s;">
                  电商平台营销活动
                </el-tag>
                <el-tag
                  size="small"
                  type="info"
                  @click="useExamplePrompt('我需要为金融产品做高价值客户分层')"
                  style="cursor: pointer; padding: 6px 12px; font-size: 13px; border-radius: 4px; transition: all 0.3s;">
                  金融产品高价值客户
                </el-tag>
              </div>
            </div>
          </div>
        </el-form-item>
        <div class="flex flex-col gap-4" style="margin-top: 16px;">
          <el-form-item label="标签组数量" style="width: 100%;">
            <el-slider
              v-model="aiConfig.groupCount"
              :min="1"
              :max="100"
              :step="1"
              show-input
              style="width: 100%;">
            </el-slider>
          </el-form-item>
          <el-form-item label="每组标签数" style="width: 100%;">
            <el-slider
              v-model="aiConfig.tagCountPerGroup"
              :min="1"
              :max="100"
              :step="1"
              show-input
              style="width: 100%;">
            </el-slider>
          </el-form-item>
        </div>

        <el-form-item label="生成结果" v-if="aiResult.length > 0">
          <div class="ai-result-scroll" style="max-height: 400px; overflow-y: auto; padding-right: 8px;">
            <div v-for="(tagGroup, groupIndex) in aiResult" :key="groupIndex" class="ai-tag-group">
              <div class="flex justify-between items-center">
                <h4>{{ tagGroup.groupName || `标签组${groupIndex + 1}` }}</h4>
                <el-button
                  type="primary"
                  plain
                  size="small"
                  @click="editTagGroupName(groupIndex, tagGroup.groupName)">
                  编辑组名
                </el-button>
              </div>
              <div class="ai-tags">
                <div v-for="(tag, tagIndex) in tagGroup.tags" :key="tagIndex" class="tag-item">
                  <el-tag
                    type="info"
                    size="small"
                    style="margin-right: 8px; margin-bottom: 8px;">
                    {{ tag.name }}
                    <el-button
                      type="text"
                      size="small"
                      @click.stop="editTagName(groupIndex, tagIndex, tag.name)"
                      style="margin-left: 4px;"
                      title="编辑标签名称">
                      <el-icon><Edit /></el-icon>
                    </el-button>
                    <el-button
                      type="text"
                      size="small"
                      @click.stop="deleteTag(groupIndex, tagIndex)"
                      style="margin-left: 4px; color: #F56C6C;"
                      title="删除标签">
                      <el-icon><Delete /></el-icon>
                    </el-button>
                  </el-tag>
                </div>
                <div class="add-tag-input" v-if="tagGroup.showAddInput">
                  <el-input
                    v-model="tagGroup.newTagName"
                    size="small"
                    placeholder="输入新标签名称"
                    @keyup.enter="addTag(groupIndex)"
                    @blur="addTag(groupIndex)"
                    style="width: 150px; margin-right: 8px;">
                  </el-input>
                  <el-button
                    type="primary"
                    size="small"
                    @click="addTag(groupIndex)">
                    添加
                  </el-button>
                </div>
                <el-button
                  type="success"
                  plain
                  size="small"
                  @click="showAddTagInput(groupIndex)"
                  v-if="!tagGroup.showAddInput">
                  添加标签
                </el-button>
              </div>
            </div>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="aiDialogVisible = false">取消</el-button>
          <el-button
            type="primary"
            @click="confirmAiResult"
            :disabled="aiResult.length === 0">
            确认创建
          </el-button>
          <el-button
            type="success"
            @click="generateTagsByAi"
            :loading="aiLoading"
            v-preventReClick="1000">
            生成标签
          </el-button>
        </div>
      </template>
    </el-dialog>
  </div>
</template>
<style lang="scss" scoped>
/* AI按钮现代化样式 */
.ai-button {
  position: relative;
  overflow: hidden;
  transition: all 0.3s ease;
  box-shadow: 0 2px 8px rgba(103, 194, 58, 0.3);
  border-radius: 8px;
}

.ai-button:hover {
  transform: translateY(-2px);
  box-shadow: 0 4px 12px rgba(103, 194, 58, 0.4);
  background-color: #67c23a;
  color: white;
}

.ai-button:active {
  transform: translateY(0);
  box-shadow: 0 2px 6px rgba(103, 194, 58, 0.3);
}

/* 魔法棒图标动画效果 */
.ai-button :deep(.el-icon) {
  animation: pulse 2s infinite;
}

@keyframes pulse {
  0% {
    transform: scale(1);
    opacity: 1;
  }
  50% {
    transform: scale(1.1);
    opacity: 0.8;
  }
  100% {
    transform: scale(1);
    opacity: 1;
  }
}

/* AI生成结果样式 */
.ai-tag-group {
  margin-bottom: 16px;
  padding: 12px;
  background-color: #f5f7fa;
  border-radius: 4px;

  h4 {
    margin: 0 0 12px 0;
    font-size: 14px;
    font-weight: 600;
    color: #303133;
  }
}

.ai-tags {
  display: flex;
  flex-wrap: wrap;
}

.ai-result-scroll {
  scrollbar-width: thin;
  scrollbar-color: #d9d9d9 #f0f0f0;
}

.ai-result-scroll::-webkit-scrollbar {
  width: 6px;
  height: 6px;
}

.ai-result-scroll::-webkit-scrollbar-track {
  background: #f0f0f0;
  border-radius: 3px;
}

.ai-result-scroll::-webkit-scrollbar-thumb {
  background: #d9d9d9;
  border-radius: 3px;
}

.ai-result-scroll::-webkit-scrollbar-thumb:hover {
  background: #bfbfbf;
}
</style>
