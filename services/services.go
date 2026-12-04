// Package services 是业务逻辑层，按领域分子包。
// services 不接触 *gorm.DB：需要事务时调用 Transactor 接口，
// 事务通过 context 传给仓储。仓储接口定义在本层。
// 依赖规则：只依赖 model 与 pkg，不依赖 repository、transports。
package services
