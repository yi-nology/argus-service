// custom_ops_tenant.go —— 租户平台准入矩阵手挂路由的响应/参数渲染
// （v9.7.0；自 custom_ops.go 拆出，400 行阈值纪律）。

package main

// tenantPlatformPathParams /console/tenant-platforms/{tenant}/{platform}
// 路径参数块（tenant + platform 两段）。
func tenantPlatformPathParams(e *emitter) {
	e.line("parameters:")
	e.push()
	e.line("- name: tenant")
	e.push()
	e.line("in: path")
	e.line("required: true")
	e.line("schema:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("租户 ID（非空、无空白/路径分隔符）"))
	e.pop()
	e.pop()
	e.line("- name: platform")
	e.push()
	e.line("in: path")
	e.line("required: true")
	e.line("schema:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("平台键（SupportedPlatforms 词表）"))
	e.pop()
	e.pop()
	e.pop()
}

// renderCustomOpTenantsList tenants-list 的响应渲染（GET /console/tenants）。
func renderCustomOpTenantsList(e *emitter, op customOp) {
	e.line("responses:")
	e.push()
	e.line("'200':")
	e.push()
	e.line("description: %s", q("成功（信封 data=TenantsData）"))
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	renderEnvelopeData(e, "TenantsData")
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.line("default:")
	e.push()
	renderError(e)
	e.pop()
}

// renderCustomOpTenantPlatformMatrix tenant-platforms-matrix 的响应渲染
// （GET /console/tenant-platforms）。
func renderCustomOpTenantPlatformMatrix(e *emitter, op customOp) {
	e.line("responses:")
	e.push()
	e.line("'200':")
	e.push()
	e.line("description: %s", q("成功（信封 data=TenantPlatformMatrixData）"))
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	renderEnvelopeData(e, "TenantPlatformMatrixData")
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.line("default:")
	e.push()
	renderError(e)
	e.pop()
}

// renderCustomOpTenantPlatformSet tenant-platform-set 的响应渲染
// （PUT /console/tenant-platforms/{tenant}/{platform}）。
func renderCustomOpTenantPlatformSet(e *emitter, op customOp) {
	tenantPlatformPathParams(e)
	e.line("requestBody:")
	e.push()
	e.line("required: true")
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	e.line("schema:")
	e.push()
	e.line("$ref: %s", q("#/components/schemas/TenantPlatformToggleInput"))
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.line("responses:")
	e.push()
	e.line("'200':")
	e.push()
	e.line("description: %s", q("成功（信封 data=TenantPlatformToggleData）"))
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	renderEnvelopeData(e, "TenantPlatformToggleData")
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.line("default:")
	e.push()
	renderError(e)
	e.pop()
}

// renderCustomOpTenantPlatformReset tenant-platform-reset 的响应渲染
// （DELETE /console/tenant-platforms/{tenant}/{platform}）。
func renderCustomOpTenantPlatformReset(e *emitter, op customOp) {
	tenantPlatformPathParams(e)
	e.line("responses:")
	e.push()
	e.line("'200':")
	e.push()
	e.line("description: %s", q("成功（信封 data={tenant, platform, deleted}）"))
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	renderEnvelopeData(e, "TenantPlatformToggleData")
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.line("default:")
	e.push()
	renderError(e)
	e.pop()
}
