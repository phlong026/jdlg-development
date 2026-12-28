// 使用组件入口，避免从根入口再次引入全量安装器。
import { makeInstaller } from 'element-plus/es/make-installer'
import { ElAlert } from 'element-plus/es/components/alert/index'
import { ElButton } from 'element-plus/es/components/button/index'
import { ElDatePicker } from 'element-plus/es/components/date-picker/index'
import { ElDialog } from 'element-plus/es/components/dialog/index'
import { ElDrawer } from 'element-plus/es/components/drawer/index'
import { ElDropdown } from 'element-plus/es/components/dropdown/index'
import { ElEmpty } from 'element-plus/es/components/empty/index'
import { ElForm } from 'element-plus/es/components/form/index'
import { ElIcon } from 'element-plus/es/components/icon/index'
import { ElInput } from 'element-plus/es/components/input/index'
import { ElLoading } from 'element-plus/es/components/loading/index'
import { ElMessage } from 'element-plus/es/components/message/index'
import { ElPagination } from 'element-plus/es/components/pagination/index'
import { ElSelect } from 'element-plus/es/components/select/index'
import { ElSwitch } from 'element-plus/es/components/switch/index'
import { ElTable } from 'element-plus/es/components/table/index'
import { ElTabs } from 'element-plus/es/components/tabs/index'

// 各组件同时注册其子项，如 ElTableColumn、ElOption 与 ElTabPane。
export default makeInstaller([
  ElAlert, ElButton, ElDatePicker, ElDialog, ElDrawer, ElDropdown, ElEmpty,
  ElForm, ElIcon, ElInput, ElLoading, ElMessage, ElPagination, ElSelect,
  ElSwitch, ElTable, ElTabs,
])
