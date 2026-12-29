---
name: advisory-review
description: Compare a session timeline with manually verified public advisory metadata to review timing around disclosure.
---

## 中文

只使用调查员人工核实的本地公开通告元数据，核对发布者、产品、协议和 UTC 发布时间。
协议相同且同一条留存事件满足全部信号时，对照中心接收时间与披露前后各 30 天的窗口。
核对离线补传造成的时间差，仅报告时间与信号重合情况。
披露前的记录或没有匹配的通告均不足以确认零日漏洞，止于时间线复核。

## English

Use only local public advisory metadata verified by a human reviewer and check the issuer, product, protocol and UTC publication time.
For a matching protocol and a single retained event with all required signals, compare center receipt time with the 30 days on either side of disclosure.
Account for delayed uploads after disconnection and report only timing and signal overlap.
Stop at timeline review because neither an earlier event nor an unmatched advisory search establishes a zero-day vulnerability.
