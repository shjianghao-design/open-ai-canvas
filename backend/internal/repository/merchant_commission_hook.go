package repository

import (
	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M4：结算事务内的佣金生成钩子。
//
// 设计约束（指令原文）：
// - 结算成功才记账，预占不确认收益；
// - 同事务完成（禁止无持久记录的异步回调）；
// - 幂等键（order_id + settlement_round）防重复入账；
// - 佣金失败不静默：错误向上传播使整个结算事务回滚（订单保持未结算，可重试），
//   避免出现"订单已结算但佣金丢失"的漏记账状态。
// - 历史订单（无 OwnerMerchantID）与费率为 0 的商户不计佣（跳过，非错误）。

// SettleCommissionTxFunc 供 app 层注入佣金计算逻辑（避免 repository 反向依赖 app 包）。
// 返回 (created, error)：created=false 表示幂等跳过或无需计佣。
type SettleCommissionTxFunc func(tx *gorm.DB, order *model.BillingOrder) (bool, error)

// settleCommissionHook 由 app 层在 Service 构造时注入；nil = 未启用佣金（兼容旧测试）。
var settleCommissionHook SettleCommissionTxFunc

// SetSettleCommissionHook 注入佣金生成钩子（app 层启动时调用一次）。
func SetSettleCommissionHook(fn SettleCommissionTxFunc) {
	settleCommissionHook = fn
}

// settleCommissionInTx 在结算事务内调用佣金钩子。
func (r *Repository) settleCommissionInTx(tx *gorm.DB, order *model.BillingOrder) error {
	if settleCommissionHook == nil || order == nil || order.OwnerMerchantID == "" {
		return nil // 无钩子或平台原价订单：跳过
	}
	_, err := settleCommissionHook(tx, order)
	return err
}
