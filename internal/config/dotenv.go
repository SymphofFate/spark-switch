package config

import (
	"errors"
	"fmt"
	"os"

	"github.com/joho/godotenv"
)

// DefaultEnvFile 是本地开发默认读取的环境变量文件。
// 路径相对于进程当前工作目录，因此启动服务时应在项目根目录执行。
const DefaultEnvFile = ".env"

// LoadDotEnv 读取 path 指向的 .env 文件，并把其中的键值对写入当前进程的环境变量。
//
// 返回值 loaded 表示是否真的读取了一个存在的文件，方便启动日志说明配置来源。
//
// 行为约定：
//   - 文件不存在：返回 (false, nil)。生产环境没有 .env 是正常情况，不应阻止启动；
//   - 文件存在且解析成功：返回 (true, nil)；
//   - 已经存在的环境变量不会被覆盖，因此优先级是：
//     进程环境变量（Shell、Docker 等注入）> .env 文件 > 代码默认值；
//   - 文件存在但读取或解析失败：返回错误，由调用方终止启动（fail fast）。
//
// 这里使用 godotenv，而不是自己按行 split：它处理了注释、空行、引号、export 前缀等细节。
// 注意：本函数只负责把文件内容写入环境变量；类型解析与校验仍然统一由 Load 完成，
// 这样“配置从哪来”和“配置是否合法”是两件独立的事情。
func LoadDotEnv(path string) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("检查环境变量文件 %s: %w", path, err)
	}

	if err := godotenv.Load(path); err != nil {
		return false, fmt.Errorf("加载环境变量文件 %s: %w", path, err)
	}

	return true, nil
}
