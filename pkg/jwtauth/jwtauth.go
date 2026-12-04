// Package jwtauth 负责 Access Token 的签发与校验（HS256，算法写死，
// 防 alg 混淆）。校验通过后仍需检查所属登录未吊销、用户有效。
package jwtauth
