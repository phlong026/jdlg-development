<template>
	<div class="">
				<el-form
					ref="form"
					:rules="rules"
					:model="form"
					label-position="right"
					label-width="100px"
					:scroll-into-view-options="true">
					<el-form-item label="时间:" prop="time" aria-required="true">
						<el-date-picker
							v-model="form.time"
							type="daterange"
							range-separator="至"
							start-placeholder="开始日期"
							end-placeholder="结束日期"></el-date-picker>
							<br/>
							<span style="color: #f00; font-size: 12px;">
                              请选择指定时间段内客户的与员工的会话内容进行热词分析(受限于大模型的单词会话,每次分析建议时间间隔小一点)
                         </span>
					</el-form-item>
		        </el-form>
	</div>
</template>

<script lang="ts">
import { aiHotWordAnalysis } from './api'
import { timeForm } from '../fileSecurity/report'

export default timeForm(aiHotWordAnalysis, '请输入客户与员工的聊天时间段')
</script>

<style lang="scss" scoped></style>
