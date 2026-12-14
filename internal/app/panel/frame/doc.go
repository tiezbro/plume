// Package frame 实现 Plume 右侧多标签面板容器的唯一运行态编排器（Controller）、
// 顶栏/堆叠/拖拽调宽外框渲染、六大叶子面板生命周期组合以及契约插件面板挂载与目录对账。
// 该包位于 L3 panel 垂直业务域内，仅单向组合六个叶子面板子包与 frame 内部子包，严禁横向引用其他业务域。
package frame
