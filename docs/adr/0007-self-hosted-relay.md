# 交付可单机自托管的 Go Relay

用户可以从同一主程序独立启动 Relay，自行部署客户端与 Daemon 之间的加密中继。保留原版配对、加密通信和连接恢复行为，访问 Daemon 仍须满足[客户端授权要求](0011-client-authorization.md)。无需部署 Hub，也不要求复刻上游运营的分布式集群。
