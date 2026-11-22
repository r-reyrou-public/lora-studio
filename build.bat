@echo off
cd /d "%~dp0"
rem 画面用（コンソールを出さない）
go build -ldflags "-H=windowsgui" -o lorastudio.exe . || exit /b 1
rem 試験・導入用（コンソールあり）: lorastudio_cli.exe -selftest / -install-tagger
go build -o lorastudio_cli.exe . || exit /b 1
echo built
