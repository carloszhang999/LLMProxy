#!/bin/bash
# LLMProxy 测试脚本
# 使用前请确保服务已启动: make run

BASE_URL="http://localhost:8000"
ADMIN_TOKEN="${ADMIN_TOKEN:-your-secure-admin-token}"
API_KEY="${API_KEY:-sk-test-123}"

echo "========== 1. 健康检查 =========="
curl -s "${BASE_URL}/health"
echo -e "\n"

echo "========== 2. 创建 API Key =========="
curl -s -X POST "${BASE_URL}/admin/keys/create" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"key\":\"${API_KEY}\",\"name\":\"test-key\",\"status\":0}"
echo -e "\n"

echo "========== 3. 查询 API Key =========="
curl -s -X POST "${BASE_URL}/admin/keys/get" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"key\":\"${API_KEY}\"}"
echo -e "\n"

echo "========== 4. 列表查询 API Key =========="
curl -s -X POST "${BASE_URL}/admin/keys/list" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"offset":0,"limit":20}'
echo -e "\n"

echo "========== 5. 模型列表（聚合） =========="
curl -s "${BASE_URL}/v1/models" | python3 -m json.tool 2>/dev/null || curl -s "${BASE_URL}/v1/models"
echo -e "\n"

echo "========== 6. Chat 补全（qwen3.5-9b） =========="
curl -s -X POST "${BASE_URL}/v1/chat/completions" \
  -H "Authorization: Bearer ${API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3.5-9b","messages":[{"role":"user","content":"你好"}],"stream":false}'
echo -e "\n"

echo "========== 7. Chat 补全（流式） =========="
curl -s -X POST "${BASE_URL}/v1/chat/completions" \
  -H "Authorization: Bearer ${API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3.5-9b","messages":[{"role":"user","content":"1+1等于几？"}],"stream":true}'
echo -e "\n"

echo "========== 8. Embeddings（bge-m3-310p） =========="
curl -s -X POST "${BASE_URL}/v1/embeddings" \
  -H "Authorization: Bearer ${API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"bge-m3-189","input":"什么是机器学习"}'
echo -e "\n"

echo "========== 9. 鉴权失败 - 缺少 API Key =========="
curl -s -X POST "${BASE_URL}/v1/chat/completions" \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3.5-9b","messages":[{"role":"user","content":"你好"}]}'
echo -e "\n"

echo "========== 10. 鉴权失败 - 无效 API Key =========="
curl -s -X POST "${BASE_URL}/v1/chat/completions" \
  -H "Authorization: Bearer invalid-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3.5-9b","messages":[{"role":"user","content":"你好"}]}'
echo -e "\n"

echo "========== 11. 更新 API Key 状态（禁用） =========="
curl -s -X POST "${BASE_URL}/admin/keys/update" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"key\":\"${API_KEY}\",\"status\":1}"
echo -e "\n"

echo "========== 12. 验证禁用 Key 被拒绝 =========="
curl -s -X POST "${BASE_URL}/v1/chat/completions" \
  -H "Authorization: Bearer ${API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3.5-9b","messages":[{"role":"user","content":"你好"}]}'
echo -e "\n"

echo "========== 13. 恢复 API Key 状态（启用） =========="
curl -s -X POST "${BASE_URL}/admin/keys/update" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"key\":\"${API_KEY}\",\"status\":0}"
echo -e "\n"

echo "========== 14. 批量同步 API Key =========="
curl -s -X POST "${BASE_URL}/admin/keys/sync" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"mode":"incremental","keys":[{"key":"sk-batch-001","name":"batch-key-1","status":0},{"key":"sk-batch-002","name":"batch-key-2","status":0}]}'
echo -e "\n"

echo "========== 15. 删除 API Key =========="
curl -s -X POST "${BASE_URL}/admin/keys/delete" \
  -H "X-Admin-Token: ${ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"key\":\"sk-batch-001\"}"
echo -e "\n"

echo "========== 测试完成 =========="
