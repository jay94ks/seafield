## VPN 접속 키, 가상 앱, 클라이언트 주소

| CLI / API | 인증·대상 | 원 결과·효과 |
|---|---|---|
| `vpn key add/revoke` → `add-vpn-key` / `delete-vpn-key`, 계정 카탈로그(`access`) | 본인(자격 관리 세션, `manage-credentials`) 또는 시스템 관리자. 자동화 계정은 키를 가질 수 없음 | payload `VPNKeyChange{User,Credential}` / `VPNKeyDelete{User,Credential}`, Expected는 계정 revision. 키는 한 계정에서만, 계정당 16개까지. 한 키의 변경은 그 키의 revision만 움직여 다른 세션·자격을 끊지 않음. 철회한 같은 키는 다시 등록 가능 |
| `vpn key list` → User `my-credentials` / `user-credentials` | 본인 또는 시스템 관리자 | 키 이름·별칭·공개키·만료·켜짐(개인키는 클러스터에 없음) |
| `vpn app put/delete` → `put-virtual-app` / `delete-virtual-app`, `control/virtual-apps` 책 | 그 테넌트의 `ManageNetwork`·동작별 ceiling | payload `VirtualAppPut{Tenant,App,Network,Pool,Users,Gateways,Anchors,Egress}` / `VirtualAppSelection{Tenant,App}`, Expected는 `VPNPage.AppRevision`(책 revision). 없는 테넌트·망·사용자·정회원이 아닌 노드, 앱과 같은 이름, 책이 가득 참, 키가 주소를 잡고 있는 동안의 풀 변경·삭제는 `VIRTUAL_APP_REFUSED`와 고정 문구(값은 노드 로그의 `ExplainVirtualApp`). 잘못된 풀·egress·입구 없음은 Invalid, stale revision은 ConditionFailed |
| `vpn address reserve/release` → `reserve-vpn-address` / `release-vpn-address`, `control/vpn-addresses` 책 | 키 주인(자격 관리 세션)이거나 시스템 관리자. 예약은 본인일 때 그 테넌트의 `call-service`도 필요, 해제는 키를 가진 것으로 충분 | payload `VPNAddressReserve{Tenant,App,User,Credential,Pool}` / `VPNAddressRelease`, Expected는 `VPNPage.AddressRevision`. 선언된 가상 앱·그 앱의 풀·앱의 사용자일 때만 예약, 가장 낮은 빈 주소(`VPN_ADDRESS_REFUSED`와 고정 문구, 값은 `ExplainVPNAddress`) |
| `vpn app ls`, `vpn address ls` → User `vpn` | 시스템 관리자(`ManageCluster`)는 전체. 그 밖에는 Tenant를 주면 그 테넌트 Read와 **본인 주소만**, 주지 않으면 본인 주소만 | `VPNPage{AppRevision,AddressRevision,Apps,Pools,Addresses}`, 두 책 revision은 위 쓰기의 Expected |
| `vpn key revoke`의 주소 반환 → `release-vpn-address` | 위와 같음 | 철회가 끝난 뒤 그 키의 주소를 이어서 돌려주는 두 번째 단계. 실패하면 철회는 이미 끝났다고 알리고 `vpn address release`를 안내 |
