// Package launcher 提供跨平台外部插件独立子进程启动器：
// 核验宿主私有只读 staging 常规非软链产物、剥离注入类环境变量并硬化回环 NO_PROXY，
// 通过 Unix 单进程组（Linux 附加 Pdeathsig）与 Windows KILL_ON_JOB_CLOSE Job Object 原子回收整棵子进程树。
package launcher
