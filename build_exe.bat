@echo off
rem Windows用 exe ビルド (要: Python 3 と pip)
pip install pyinstaller
pyinstaller --noconfirm --onefile --windowed --name KernelSU_AK3_Patcher kernelsu_ak3_patcher.py
echo.
echo dist\KernelSU_AK3_Patcher.exe ができました
pause
