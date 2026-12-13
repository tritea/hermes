// Package geoip 把客户端 IP 解析成离线归属地（票 25，security-design §5 C1）。
//
// 数据来自部署者下载的 ip2region xdb 文件：查询完全在本地进行，不发任何
// 外网请求，避免把登录 IP 泄露给第三方。数据库文件不入库（约 11 MB），
// 路径由 auth.region_guard.geoip_db 配置。
//
// 比对键按配置粒度构造：city（默认）用 国家|省份|城市，province 用
// 国家|省份；库里返回的原始串形如 `中国|0|广东省|深圳市|电信`，`|`
// 分隔，地区标记（`0`）与 ISP 不进键。查不到归属地的公网地址按 unknown
// 处理——触发验证，但验证通过后绝不把 unknown 写成可信地区。
package geoip

import (
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/lionsoul2014/ip2region/binding/golang/service"
)

// 地区粒度与未知地区键的封闭词汇。
const (
	GranularityCity     = "city"
	GranularityProvince = "province"
	// UnknownKey 是查不到归属地时的稳定比对键。首次登录遇到它也要走验证。
	UnknownKey = "unknown"
	// UnknownLabel 是 unknown 地区给人看的说明。
	UnknownLabel = "未知地区"
)

// ErrDisabled 表示地区解析器未启用（没有配置数据库文件）。调用方据此
// 跳过异地登录守卫，而不是把用户锁在门外。
var ErrDisabled = errors.New("geoip resolver disabled")

// Region 是一次归属地解析结果。Key 是稳定比对键（按粒度构造），Label
// 是给人看的地名（如 `中国·广东·深圳`）。
type Region struct {
	Country  string
	Province string
	City     string
	ISP      string
	Key      string
	Label    string
}

// Resolver 是地区解析能力。实现必须并发安全：登录请求会并发调用。
type Resolver interface {
	Lookup(ip string) (Region, error)
}

// Config 是解析器构造参数。IPv4DBPath 为空表示关闭（返回 disabled 解析器）。
type Config struct {
	IPv4DBPath  string
	IPv6DBPath  string
	Granularity string
}

// NormalizeGranularity 把空值与未知值收敛到 city：配置校验已挡住非法值，
// 直接构造的测试配置仍可能给零值。
func NormalizeGranularity(granularity string) string {
	if granularity == GranularityProvince {
		return GranularityProvince
	}
	return GranularityCity
}

// IsValidGranularity 报告粒度是否在封闭词汇内。
func IsValidGranularity(granularity string) bool {
	return granularity == GranularityCity || granularity == GranularityProvince
}

// IsPrivateOrLoopback 报告地址是否属于内网、回环或链路本地范围。这些
// 地址直接放行且不覆盖可信地区（票 25）。空串与无法解析的地址也按
// “不可信地区信息”处理为 true：宁可跳过守卫，也不把用户锁在门外。
func IsPrivateOrLoopback(ip string) bool {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return true
	}
	if parsed.IsLoopback() || parsed.IsUnspecified() {
		return true
	}
	if v4 := parsed.To4(); v4 != nil {
		switch {
		case v4[0] == 10, // 10.0.0.0/8
			v4[0] == 127,                     // 127.0.0.0/8
			v4[0] == 169 && v4[1] == 254,     // 169.254.0.0/16
			v4[0] == 172 && v4[1]&0xf0 == 16, // 172.16.0.0/12
			v4[0] == 192 && v4[1] == 168:     // 192.168.0.0/16
			return true
		}
		return false
	}
	// IPv6：::1、fc00::/7 唯一本地地址、fe80::/10 链路本地。
	// net.ParseIP 对 IPv4 已走上面的 To4 分支，这里只看 16 字节形式。
	if parsed[0]&0xfe == 0xfc || (parsed[0] == 0xfe && parsed[1]&0xc0 == 0x80) {
		return true
	}
	return false
}

// RegionFromRaw 把 ip2region 的原始串解析成 Region。raw 为空或全部字段
// 都是 `0` 时返回 unknown。granularity 决定 Key 的组成。
//
// 兼容两种数据格式（官方 xdb 不同版本输出不同）：
//   - 旧格式：国家|区域|省份|城市|ISP，区域字段几乎总是 `0`，如
//     `中国|0|广东省|深圳市|电信`；
//   - 新格式：国家|省份|城市|ISP|国家代码，如
//     `中国|江苏省|南京市|南京新锋信息|CN`。
//
// 判定规则：第二段不是 `0` 时按新格式解析，否则按旧格式。两种格式的
// 省份/城市/ISP 都落在不同下标，混用会把省份当成城市，必须区分。
func RegionFromRaw(raw, granularity string) Region {
	parts := strings.Split(raw, "|")
	field := func(index int) string {
		if index < 0 || index >= len(parts) {
			return ""
		}
		value := strings.TrimSpace(parts[index])
		if value == "0" {
			return ""
		}
		return value
	}
	provinceIndex, cityIndex, ispIndex := 2, 3, 4
	if len(parts) >= 2 && field(1) != "" {
		// 新格式：第二段是省份（旧格式这里是区域标记 `0`）。
		provinceIndex, cityIndex, ispIndex = 1, 2, 3
	}
	region := Region{
		Country:  field(0),
		Province: field(provinceIndex),
		City:     field(cityIndex),
		ISP:      field(ispIndex),
	}
	region.Key = RegionKey(region.Country, region.Province, region.City, granularity)
	region.Label = RegionLabel(region.Country, region.Province, region.City)
	return region
}

// RegionKey 按粒度构造稳定比对键：空字段跳过；没有任何地名时返回
// unknown。原始地名里的“省/市”后缀保留——同一地点在库里总是同一写法，
// 保留后缀反而让键更稳定。
func RegionKey(country, province, city, granularity string) string {
	fields := []string{country, province}
	if NormalizeGranularity(granularity) == GranularityCity {
		fields = append(fields, city)
	}
	kept := make([]string, 0, len(fields))
	for _, value := range fields {
		if value = strings.TrimSpace(value); value != "" && value != "0" {
			kept = append(kept, value)
		}
	}
	if len(kept) == 0 {
		return UnknownKey
	}
	return strings.Join(kept, "|")
}

// RegionLabel 生成人话地名（如 `中国·广东·深圳`）：去掉省/市/自治区等
// 行政后缀，空字段跳过；全部为空时给“未知地区”。
func RegionLabel(country, province, city string) string {
	kept := make([]string, 0, 3)
	for _, value := range []string{country, province, city} {
		if value = strings.TrimSpace(value); value != "" && value != "0" {
			kept = append(kept, shortPlaceName(value))
		}
	}
	if len(kept) == 0 {
		return UnknownLabel
	}
	return strings.Join(kept, "·")
}

// placeSuffixes 是需要从地名里去掉的行政后缀。按最长匹配优先。
var placeSuffixes = []string{
	"维吾尔自治区", "壮族自治区", "回族自治区", "特别行政区",
	"自治区", "省", "市", "地区", "盟",
}

func shortPlaceName(name string) string {
	for _, suffix := range placeSuffixes {
		if trimmed, ok := strings.CutSuffix(name, suffix); ok && trimmed != "" {
			return trimmed
		}
	}
	return name
}

// MapResolver 是内存实现，供测试与离线开发使用（不依赖数据库文件）。
// 构造时复制输入，之后的读取不加锁也安全。
type MapResolver struct {
	entries     map[string]string
	granularity string
}

// NewMapResolver 用 ip → 原始 ip2region 串的映射构造解析器。未登记的
// 地址返回 unknown。granularity 空值按 city 处理。
func NewMapResolver(entries map[string]string, granularity string) *MapResolver {
	copied := make(map[string]string, len(entries))
	for ip, raw := range entries {
		copied[ip] = raw
	}
	return &MapResolver{entries: copied, granularity: NormalizeGranularity(granularity)}
}

// Lookup 返回登记的地区；未登记地址按 unknown 处理，不返回错误。
func (m *MapResolver) Lookup(ip string) (Region, error) {
	raw, ok := m.entries[strings.TrimSpace(ip)]
	if !ok {
		return Region{Key: UnknownKey, Label: UnknownLabel}, nil
	}
	return RegionFromRaw(raw, m.granularity), nil
}

// disabledResolver 在未配置数据库文件时返回。Lookup 一律返回 ErrDisabled，
// 调用方据此跳过守卫（安全降级）。
type disabledResolver struct{}

// Lookup 实现 Resolver。
func (disabledResolver) Lookup(string) (Region, error) { return Region{}, ErrDisabled }

// NewResolver 构造 ip2region 解析器。IPv4DBPath 为空时返回 disabled 解析器
// 与 nil 错误——这是“未配置”而不是故障；调用方应把守卫一并关闭。
// v6 路径可选，未配置时 IPv6 查询返回空串并按 unknown 处理。
func NewResolver(cfg Config) (Resolver, error) {
	if strings.TrimSpace(cfg.IPv4DBPath) == "" {
		return disabledResolver{}, nil
	}
	v4Config, err := service.NewV4Config(service.VIndexCache, cfg.IPv4DBPath, 20)
	if err != nil {
		return nil, fmt.Errorf("failed to load geoip v4 database %s: %w", cfg.IPv4DBPath, err)
	}
	var v6Config *service.Config
	if strings.TrimSpace(cfg.IPv6DBPath) != "" {
		v6Config, err = service.NewV6Config(service.VIndexCache, cfg.IPv6DBPath, 20)
		if err != nil {
			return nil, fmt.Errorf("failed to load geoip v6 database %s: %w", cfg.IPv6DBPath, err)
		}
	}
	ip2region, err := service.NewIp2Region(v4Config, v6Config)
	if err != nil {
		return nil, fmt.Errorf("failed to open geoip databases: %w", err)
	}
	return &ip2regionResolver{service: ip2region, granularity: NormalizeGranularity(cfg.Granularity)}, nil
}

// ip2regionResolver 包装官方并发安全服务。Close 由装配层在应用关闭时调用。
type ip2regionResolver struct {
	service     *service.Ip2Region
	granularity string
}

// Lookup 查询归属地。服务内部按 IPv4/IPv6 分派；未配置 v6 时 v6 查询
// 返回空串，按 unknown 处理。
func (r *ip2regionResolver) Lookup(ip string) (Region, error) {
	raw, err := r.service.Search(strings.TrimSpace(ip))
	if err != nil {
		return Region{}, fmt.Errorf("failed to search geoip for %s: %w", ip, err)
	}
	return RegionFromRaw(raw, r.granularity), nil
}

// Close 释放 searcher 池。可重复调用。
func (r *ip2regionResolver) Close() error {
	if r.service != nil {
		r.service.Close()
		r.service = nil
	}
	return nil
}
