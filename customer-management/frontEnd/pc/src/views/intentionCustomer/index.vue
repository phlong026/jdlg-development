<script>
import * as api from './api'
import aev from './aev.vue'
import synch from './synch.vue'
import { createConversationPage } from '../conversationPage'

export default createConversationPage('customerIntent', api, { aev, synch })
</script>
<template>
	<div>
		<div class="warning">
			<a href="https://www.iyque.cn?utm_source=iyquecode" target="_blank">
				<strong>
					源雀Scrm-是基于Java源码交付的企微SCRM,帮助企业构建高度自由安全的私域平台。:https://www.iyque.cn/
				</strong>
			</a>
		</div>

		<el-tabs v-model="activeName">

			<el-tab-pane label="AI意向客户" name="first">


				<div class="warning">
					<strong>
						依据客户规则,借助AI大模型对客户的聊天内容进行语义分析,判断是否是意向客户 。
					</strong>
		        </div>



				<div class="g-card">
					<el-form class="searchForm" ref="searchForm" :model="aiQueryParm" label-width="" inline>

						<el-form-item label="是否意向客户:" prop="value3">
							<el-select
								:model-value="aiQueryParm.warning ?? ''"
								@update:model-value="changeWarning"
								collapse-tags
								collapse-tags-tooltip
								:max-collapse-tags="2"
								placeholder="全部"
								style="width: 260px">
								<el-option
									v-for="item in options"
									:key="item.key"
									:label="item.key"
									:value="item.val" />
							</el-select>
						</el-form-item>

					<el-form-item label="客户名称:" prop="value3">
						<el-input v-model="aiQueryParm.employeeName" placeholder=""></el-input>
					</el-form-item>


					<el-form-item label="所属员工:" prop="value3">
						<el-input v-model="aiQueryParm.customerName" placeholder=""></el-input>
					</el-form-item>

					<el-form-item label="时间:">
						<el-date-picker
							v-model="aiQueryParm.time"
							type="daterange"
							range-separator="至"
							start-placeholder="开始日期"
							end-placeholder="结束日期"></el-date-picker>
					</el-form-item>

					<el-form-item>
						<el-button type="primary" @click="getAIData">查询</el-button>
						<el-button @click="resttingAi">重置</el-button>
					</el-form-item>
				</el-form>

					<div class="fxbw">
						<el-button type="primary" @click=";(form = {}), (dialogAiVisible = true)">AI意向客户分析</el-button>
					</div>



					<el-table
						:data="aiList"
						tooltip-effect="dark"
						highlight-current-row
						@selection-change="selectRules">
						<!-- <el-table-column type="selection" width="50" align="center"></el-table-column> -->
						<el-table-column label="客户名称" prop="employeeName"/>
						<el-table-column label="所属员工" prop="customerName"/>

						<el-table-column label="是否是意向客户" prop="warning" :formatter="formatWarning">

						</el-table-column>

						<!-- 新增的“数据分析时间范围”列 -->
						<el-table-column label="数据分析时间范围">
							<template #default="{ row }">
							{{ formatDateTimeRange(row.startTime, row.endTime) }}
							</template>
						</el-table-column>

						<el-table-column label="意向提示" prop="msg" />
						<el-table-column label="分析时间" prop="createTime" />
					</el-table>
					<pagination
						v-show="aiTotal > 0"
						:total="aiTotal"
						v-model:page="aiQueryParm.page"
						v-model:limit="aiQueryParm.size"
						@pagination="findAiAnalysisMsgAudits()" />

						<el-dialog title="AI意向客户分析" v-model="dialogAiVisible" width="80%" :close-on-click-modal="false">
							<synch v-if="dialogAiVisible" :data="form" ref="synch"></synch>
							<template #footer>
								<el-button @click="dialogAiVisible = false">取消</el-button>
								<el-button type="primary" @click="submitAiVisible" v-loading="loading">确定</el-button>
							</template>
						</el-dialog>
				</div>

			</el-tab-pane>

			<el-tab-pane label="AI分析规则" name="second">
				<div class="g-card">
					<el-form class="searchForm" ref="searchForm" :model="aiRuleParm" label-width="" inline>

						<el-form-item label="规则状态:" prop="value3">
							<el-select
								:model-value="aiRuleParm.ruleStatus ?? ''"
								@update:model-value="changeRuleStatus"
								collapse-tags
								collapse-tags-tooltip
								:max-collapse-tags="2"
								placeholder="全部"
								style="width: 260px">
								<el-option
									v-for="item in aiRuleOptions"
									:key="item.key"
									:label="item.key"
									:value="item.val" />
							</el-select>
						</el-form-item>


					<el-form-item>
						<el-button type="primary" @click="getAIRuleData">查询</el-button>
						<el-button @click="resttingRuleAi">重置</el-button>
					</el-form-item>
				</el-form>


				   <div class="fxbw">
						<el-button type="primary" @click=";(form = {}), (dialogVisible = true)">新建</el-button>
						<el-button :disabled="!multipleSelection.length" @click="handleStatusChange()" type="danger">批量启用或停用</el-button>
					</div>
					<el-table
						:data="aiRuleList"
						tooltip-effect="dark"
						highlight-current-row
						@selection-change="selectRules">
						<el-table-column type="selection" width="50" align="center"></el-table-column>
						<el-table-column label="规则内容" prop="ruleContent"/>
						<el-table-column label="状态" prop="ruleStatus">
						<template #default="{ row }">
							<el-switch
								v-model="row.ruleStatus" disabled
							></el-switch>
						</template>
					    </el-table-column>



						<el-table-column label="是否默认" prop="defaultRule" :formatter="formatDefaultRule">
						</el-table-column>
						<el-table-column label="创建时间" prop="createTime" />

						<el-table-column label="操作" fixed="right">
							<template #default="{ row }">
								<el-button text  :disabled="row.defaultRule" @click=";(form = JSON.parse(JSON.stringify(row))), (dialogVisible = true)">编辑</el-button>
								<el-button text  :disabled="row.defaultRule" @click="del(row.id)">删除</el-button>
							</template>
						</el-table-column>

					</el-table>
					<pagination
						v-show="aiRuleTotal > 0"
						:total="aiRuleTotal"
						v-model:page="aiRuleParm.page"
						v-model:limit="aiRuleParm.size"
						@pagination="findIYqueMsgRules()" />

						<el-dialog :title="form.id ? '编辑' : '新建'" v-model="dialogVisible" width="80%" :close-on-click-modal="false">
							<aev v-if="dialogVisible" :data="form" ref="aev"></aev>
							<template #footer>
								<el-button @click="dialogVisible = false">取消</el-button>
								<el-button type="primary" @click="submit" v-loading="loading">确定</el-button>
							</template>
						</el-dialog>





				</div>

			</el-tab-pane>
		</el-tabs>


	</div>
</template>

<style scoped lang="scss">
.warning {
	padding: 8px 16px;
	background-color: #fff6f7;
	border-radius: 4px;
	border-left: 5px solid #fe6c6f;
	margin: 20px 0;
	line-height: 40px;
}

.like {
	cursor: pointer;
	font-size: 25px;
	display: inline-block;
}
</style>
