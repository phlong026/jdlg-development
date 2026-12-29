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
                               请选择员工与客户指定时间段内的聊天内容进行预审
                         </span>
					</el-form-item>
		        </el-form>
	</div>
</template>

<script lang="ts">
import { buildAISessionWarning } from './api'
import { createRangeDialog } from '../conversationDialogs'

export default createRangeDialog(2, buildAISessionWarning)
</script>

<style lang="scss" scoped></style>
