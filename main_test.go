package main

import "testing"

// 无参数调用只打印帮助并正常返回；确认入口接线不会误触发退出。
func TestMain_ShowsHelpAndReturns(t *testing.T) {
	main()
}
