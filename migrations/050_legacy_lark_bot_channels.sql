-- Convert Bot configurations saved by the old Feishu/Lark CLI implementation.
-- Run between 036 and 037 during the Bot maintenance window, with workers disabled.
-- Old group targets cannot be used as bound users under the enterprise IM model.
UPDATE notification_bots
SET channel = JSON_UNQUOTE(JSON_EXTRACT(payload, '$.provider')),
    receive_slot = IF(enabled = 1 AND interaction_enabled = 1,
        CONCAT(JSON_UNQUOTE(JSON_EXTRACT(payload, '$.provider')), ':', SHA2(external_app_id, 256)), NULL),
    payload = JSON_REMOVE(
        JSON_SET(payload, '$.channel', JSON_UNQUOTE(JSON_EXTRACT(payload, '$.provider')),
            '$.tenantState', 'awaiting_confirmation', '$.writeApproval', 'readonly'),
        '$.provider', '$.target')
WHERE config_version > 0
  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(payload, '$.channel')), '') = ''
  AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.provider')) IN ('feishu', 'lark');
