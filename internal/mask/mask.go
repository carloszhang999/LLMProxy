package mask

func KeyPrefix(key string) string {
	if len(key) > 4 {
		return key[:4]
	}
	return "****"
}

func Key(key string) string {
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "****" + key[len(key)-4:]
}
