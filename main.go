package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"apiconsume/utils"
)

const (
	requestTimeout = 60 * time.Second
)

type ErrorResponse struct {
	Attempt int    `json:"attempt"`
	Error   string `json:"error"`
}

type Config struct {
	URLBase string
	Lojas   []string
}

func main() {
	cwd, err := os.Getwd()
	if err != nil {
		log.Fatalf("Erro ao obter diretório atual: %v", err)
	}

	envPath := cwd + "/.env"
	
	config, err := loadConfig(envPath)
	if err != nil {
		log.Fatalf("Erro carregando .env: %v", err)
	}

	if len(config.Lojas) == 0 {
		log.Fatal("Nenhuma loja encontrada na variável LOJAS do .env")
	}

	log.Printf("Iniciando processamento para %d lojas: %v", len(config.Lojas), config.Lojas)
	
	var wg sync.WaitGroup

	for _, lojaID := range config.Lojas {
		wg.Add(1)
		
		go func(id string) {
			defer wg.Done()
			runStoreLoop(id, config.URLBase, cwd)
		}(lojaID)
	}

	wg.Wait()
}

func runStoreLoop(lojaID, urlBase, cwd string) {
	rateClient := utils.NewRateLimitClient(lojaID)
	
	responsePath := filepath.Join(cwd, fmt.Sprintf("response_%s.json", lojaID))
	errorLogPath := filepath.Join(cwd, fmt.Sprintf("errors_%s.json", lojaID))

	var errorsList []ErrorResponse
	attempt := 0

	urlRequest := buildURL(urlBase, lojaID)

	log.Printf("[%s] Loop iniciado.", lojaID)

	for {
		attempt++
		if attempt%10 == 0 {
			log.Printf("[%s] Requisição #%d ...", lojaID, attempt)
		}

		body, status, err := doSingleRequest(rateClient, urlRequest)

		if err == nil && status == 200 {
			writeFile(responsePath, body)
			continue
		}

		msg := fmt.Sprintf("Status %d - %v", status, err)
		log.Printf("[%s] Erro: %s", lojaID, msg)
		
		errorsList = append(errorsList, ErrorResponse{Attempt: attempt, Error: msg})
		saveErrors(errorLogPath, errorsList)
		
		time.Sleep(5 * time.Second)
	}
}

func loadConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("erro ao abrir .env: %w", err)
	}
	defer file.Close()

	config := &Config{}

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()

		if strings.HasPrefix(line, "URL=") {
			config.URLBase = strings.TrimPrefix(line, "URL=")
		}
		
		if strings.HasPrefix(line, "LOJAS=") {
			raw := strings.TrimPrefix(line, "LOJAS=")
			parts := strings.Split(raw, ",")
			for _, p := range parts {
				clean := strings.TrimSpace(p)
				if clean != "" {
					config.Lojas = append(config.Lojas, clean)
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	if config.URLBase == "" {
		return nil, fmt.Errorf("URL não encontrada no .env")
	}

	return config, nil
}

func buildURL(urlBase, lojaID string) string {
	return fmt.Sprintf("%s?lojaId=%s", urlBase, lojaID)
}

func doSingleRequest(rl *utils.RateLimitClient, url string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, 0, err
	}

	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := rl.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

func writeFile(path string, data []byte) {
	dir := filepath.Dir(path)
	baseName := filepath.Base(path)
	
	tmp, err := os.CreateTemp(dir, fmt.Sprintf("tmp-%s-*.tmp", baseName))
	if err != nil {
		log.Printf("Erro ao criar arquivo temporário para %s: %v", baseName, err)
		return
	}
	tmpName := tmp.Name()
	
	defer func() {
		tmp.Close() 
		if _, err := os.Stat(tmpName); err == nil {
			os.Remove(tmpName) 
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		log.Printf("Erro ao escrever arquivo temporário: %v", err)
		return
	}
	if err := tmp.Sync(); err != nil {
		log.Printf("Erro ao sincronizar arquivo: %v", err)
		return
	}
	
	tmp.Close()

	if err := os.Rename(tmpName, path); err != nil {
		log.Printf("Erro ao mover arquivo final %s: %v", path, err)
	}
}

func saveErrors(path string, errors []ErrorResponse) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		log.Printf("Erro ao criar arquivo de erros %s: %v", path, err)
		return
	}
	defer file.Close()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(errors); err != nil {
		log.Printf("Erro ao encodar JSON de erros: %v", err)
	}
}