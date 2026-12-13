package geoip_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/geoip"
)

// TestRegionFromRaw 表驱动覆盖 ip2region 原始串到稳定地区键/人话地名的
// 映射（city 与 province 两种粒度）。
func TestRegionFromRaw(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		granularity string
		wantKey     string
		wantLabel   string
	}{
		{
			name:        "城市级默认：完整地名",
			raw:         "中国|0|广东省|深圳市|电信",
			granularity: geoip.GranularityCity,
			wantKey:     "中国|广东省|深圳市",
			wantLabel:   "中国·广东·深圳",
		},
		{
			name:        "省份级：只保留国家与省份",
			raw:         "中国|0|广东省|深圳市|电信",
			granularity: geoip.GranularityProvince,
			wantKey:     "中国|广东省",
			wantLabel:   "中国·广东·深圳",
		},
		{
			name:        "空粒度按城市级兜底",
			raw:         "中国|0|北京市|北京市|联通",
			granularity: "",
			wantKey:     "中国|北京市|北京市",
			wantLabel:   "中国·北京·北京",
		},
		{
			name:        "省份为空：跳过空字段",
			raw:         "中国|0|0|上海市|移动",
			granularity: geoip.GranularityCity,
			wantKey:     "中国|上海市",
			wantLabel:   "中国·上海",
		},
		{
			name:        "新格式：国家|省份|城市|ISP|国家代码",
			raw:         "中国|江苏省|南京市|南京新锋信息|CN",
			granularity: geoip.GranularityCity,
			wantKey:     "中国|江苏省|南京市",
			wantLabel:   "中国·江苏·南京",
		},
		{
			name:        "新格式：直辖市",
			raw:         "中国|北京市|北京市|0|CN",
			granularity: geoip.GranularityCity,
			wantKey:     "中国|北京市|北京市",
			wantLabel:   "中国·北京·北京",
		},
		{
			name:        "新格式：海外",
			raw:         "United States|California|Mountain View|Google LLC|US",
			granularity: geoip.GranularityCity,
			wantKey:     "United States|California|Mountain View",
			wantLabel:   "United States·California·Mountain View",
		},
		{
			name:        "全部为 0：unknown",
			raw:         "0|0|0|0|0",
			granularity: geoip.GranularityCity,
			wantKey:     geoip.UnknownKey,
			wantLabel:   geoip.UnknownLabel,
		},
		{
			name:        "空串：unknown",
			raw:         "",
			granularity: geoip.GranularityCity,
			wantKey:     geoip.UnknownKey,
			wantLabel:   geoip.UnknownLabel,
		},
		{
			name:        "字段不足不越界",
			raw:         "中国|0|浙江省",
			granularity: geoip.GranularityCity,
			wantKey:     "中国|浙江省",
			wantLabel:   "中国·浙江",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := geoip.RegionFromRaw(tc.raw, tc.granularity)
			assert.Equal(t, tc.wantKey, got.Key)
			assert.Equal(t, tc.wantLabel, got.Label)
		})
	}
}

func TestIsPrivateOrLoopback(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1":       true,
		"127.9.9.9":       true,
		"10.0.0.1":        true,
		"172.16.0.1":      true,
		"172.31.255.1":    true,
		"192.168.1.1":     true,
		"169.254.1.1":     true,
		"::1":             true,
		"fc00::1":         true,
		"fd12:3456::1":    true,
		"fe80::1":         true,
		"":                true,
		"not-an-ip":       true,
		"8.8.8.8":         false,
		"114.114.114.114": false,
		"172.32.0.1":      false,
		"2001:4860::8888": false,
	}
	for ip, want := range cases {
		assert.Equal(t, want, geoip.IsPrivateOrLoopback(ip), "IP %q", ip)
	}
}

func TestMapResolver(t *testing.T) {
	resolver := geoip.NewMapResolver(map[string]string{
		"114.114.114.114": "中国|0|江苏省|南京市|电信",
		"1.2.4.8":         "中国|0|广东省|深圳市|电信",
	}, geoip.GranularityCity)

	region, err := resolver.Lookup("114.114.114.114")
	require.NoError(t, err)
	assert.Equal(t, "中国|江苏省|南京市", region.Key)
	assert.Equal(t, "中国·江苏·南京", region.Label)

	// 未登记地址按 unknown 处理，不报错。
	region, err = resolver.Lookup("8.8.8.8")
	require.NoError(t, err)
	assert.Equal(t, geoip.UnknownKey, region.Key)
	assert.Equal(t, geoip.UnknownLabel, region.Label)

	// 构造后修改输入不影响解析器（复制语义）。
	entries := map[string]string{"9.9.9.9": "中国|0|北京市|北京市|联通"}
	resolver = geoip.NewMapResolver(entries, geoip.GranularityProvince)
	entries["9.9.9.9"] = "0|0|0|0|0"
	region, err = resolver.Lookup("9.9.9.9")
	require.NoError(t, err)
	assert.Equal(t, "中国|北京市", region.Key)
}

func TestNewResolver_DisabledWithoutPath(t *testing.T) {
	resolver, err := geoip.NewResolver(geoip.Config{})
	require.NoError(t, err)
	_, err = resolver.Lookup("8.8.8.8")
	assert.True(t, errors.Is(err, geoip.ErrDisabled), "未配置数据库时必须返回 ErrDisabled")
}

func TestNewResolver_RejectsMissingDatabase(t *testing.T) {
	_, err := geoip.NewResolver(geoip.Config{IPv4DBPath: "does-not-exist.xdb"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load geoip v4 database")
}

// TestResolver_RealData 用真实 xdb 做一次解析核对。默认跳过（数据文件不
// 入库）；设置 HERMES_GEOIP_TEST_DB=/path/to/ip2region_v4.xdb 手动运行：
//
//	HERMES_GEOIP_TEST_DB=test-dir/ip2region_v4.xdb go test ./pkg/geoip -run RealData -v
func TestResolver_RealData(t *testing.T) {
	path := os.Getenv("HERMES_GEOIP_TEST_DB")
	if path == "" {
		t.Skip("设置 HERMES_GEOIP_TEST_DB 后运行真实 xdb 校验")
	}
	resolver, err := geoip.NewResolver(geoip.Config{IPv4DBPath: path, Granularity: geoip.GranularityCity})
	require.NoError(t, err)
	if closer, ok := resolver.(interface{ Close() error }); ok {
		t.Cleanup(func() { _ = closer.Close() })
	}
	for _, ip := range []string{"114.114.114.114", "1.2.4.8", "8.8.8.8"} {
		region, err := resolver.Lookup(ip)
		require.NoError(t, err, "IP %s", ip)
		t.Logf("%s => key=%q label=%q isp=%q", ip, region.Key, region.Label, region.ISP)
	}
	region, err := resolver.Lookup("114.114.114.114")
	require.NoError(t, err)
	assert.True(t, strings.Contains(region.Key, "江苏"), "114.114.114.114 应解析到江苏，实际 %q", region.Key)
}
